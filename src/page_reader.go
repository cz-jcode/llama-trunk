package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

const (
	pageReadMaxURLs         = 4
	pageReadMaxURLBytes     = 2048
	pageReadMaxBody         = 512 << 10
	pageReadMaxMarkdown     = 8 << 10
	pageReadMaxLinks        = 12
	pageReadTimeout         = 8 * time.Second
	pageReadMaxRedirects    = 3
	pageReadConcurrentFetch = 8
)

type pageReader struct {
	client *http.Client
	slots  chan struct{}
}

type pageLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type pageResult struct {
	URL       string     `json:"url"`
	FinalURL  string     `json:"final_url,omitempty"`
	Title     string     `json:"title,omitempty"`
	Markdown  string     `json:"markdown,omitempty"`
	Links     []pageLink `json:"links,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
	Error     string     `json:"error,omitempty"`
}

func newPageReader() *pageReader {
	return &pageReader{
		slots: make(chan struct{}, pageReadConcurrentFetch),
		client: &http.Client{
			Transport: &http.Transport{
				DialContext:            dialPublicPage,
				DisableKeepAlives:      true,
				MaxResponseHeaderBytes: 32 << 10,
			},
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) > pageReadMaxRedirects {
					return errors.New("page redirect limit reached")
				}
				if via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
					return errors.New("HTTPS redirects must stay on HTTPS")
				}
				req.Header.Del("Referer")
				_, err := parsePageURL(req.URL.String())
				return err
			},
		},
	}
}

func (pr *pageReader) readPages(parent context.Context, urls []string) []pageResult {
	ctx, cancel := context.WithTimeout(parent, pageReadTimeout)
	defer cancel()

	results := make([]pageResult, len(urls))
	var running sync.WaitGroup
	for i, raw := range urls {
		running.Go(func() {
			results[i].URL = raw
			target, err := parsePageURL(raw)
			if err != nil {
				results[i].Error = err.Error()
				return
			}
			select {
			case pr.slots <- struct{}{}:
				defer func() { <-pr.slots }()
			case <-ctx.Done():
				results[i].Error = "page request timed out or was cancelled"
				return
			}
			result, err := pr.readPage(ctx, target)
			result.URL = raw
			if err != nil {
				result.Error = err.Error()
			}
			results[i] = result
		})
	}
	running.Wait()
	return results
}

func parsePageURL(raw string) (*url.URL, error) {
	if len(raw) > pageReadMaxURLBytes {
		return nil, errors.New("page URL is too long")
	}
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || target.Opaque != "" || target.User != nil ||
		(target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" {
		return nil, errors.New("use a public HTTP(S) URL without credentials")
	}
	if port := target.Port(); port != "" && (target.Scheme == "http" && port != "80" || target.Scheme == "https" && port != "443") {
		return nil, errors.New("only default HTTP and HTTPS ports are allowed")
	}
	host := strings.TrimSuffix(strings.ToLower(target.Hostname()), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		if !isPublicPageIP(addr) {
			return nil, errors.New("private or special-use addresses are not allowed")
		}
	} else {
		// Structural hostname validation: at least two non-empty labels and no
		// special-use final label. Substring checks here would be bypassable.
		labels := strings.Split(host, ".")
		if len(labels) < 2 || labels[len(labels)-1] == "" {
			return nil, errors.New("use a public internet hostname")
		}
		switch labels[len(labels)-1] {
		case "localhost", "local", "internal":
			return nil, errors.New("use a public internet hostname")
		}
	}
	target.Fragment = ""
	target.RawFragment = ""
	return target, nil
}

var blockedPageNetworks = []netip.Prefix{
	// Public-looking special-use ranges which IsGlobalUnicast still accepts.
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalPageIPv6 = netip.MustParsePrefix("2000::/3")

func isPublicPageIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.Zone() != "" || !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !globalPageIPv6.Contains(addr)) {
		return false
	}
	for _, reserved := range blockedPageNetworks {
		if reserved.Contains(addr) {
			return false
		}
	}
	return true
}

func dialPublicPage(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		if !isPublicPageIP(addr) {
			return nil, errors.New("hostname resolves to a private or special-use address")
		}
	}
	if len(addrs) == 0 {
		return nil, errors.New("hostname did not resolve")
	}

	// Connect to a checked literal so DNS cannot change between validation and dialing.
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, addr := range addrs {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
	}
	return nil, err
}

func (pr *pageReader) readPage(ctx context.Context, target *url.URL) (pageResult, error) {
	result := pageResult{}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return result, errors.New("invalid page URL")
	}
	req.Header.Set("Accept", "text/html, application/xhtml+xml, text/markdown, text/plain;q=0.9")
	req.Header.Set("User-Agent", "llama-trunk-page-reader")
	// The URL is caller-provided, but parsePageURL and dialPublicPage confine
	// every request to a public internet host: http/https only, no credentials,
	// default ports only, private and special-use ranges rejected at parse and
	// dial time, the connection pinned to the validated address (no DNS
	// rebinding), redirects re-validated and capped. This fetcher exists to
	// read public pages, so the request-forgery alert is a false positive.
	// codeql[go/request-forgery]
	resp, err := pr.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, errors.New("page request timed out or was cancelled")
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			var dnsErr *net.DNSError
			var opErr *net.OpError
			if errors.As(urlErr.Err, &dnsErr) || errors.As(urlErr.Err, &opErr) {
				return result, errors.New("public page could not be reached")
			}
			err = urlErr.Err
		}
		return result, fmt.Errorf("could not open page: %w", err)
	}
	// The close error is not actionable: the body is bounded and the
	// transport disables keep-alives, so the connection dies anyway.
	defer func() { _ = resp.Body.Close() }()
	result.FinalURL = resp.Request.URL.String()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, fmt.Errorf("page returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, pageReadMaxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return result, errors.New("page request timed out or was cancelled")
		}
		return result, errors.New("could not read page response")
	}
	if len(body) > pageReadMaxBody {
		body = body[:pageReadMaxBody]
		result.Truncated = true
	}

	contentType := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if mediaType == "" {
		contentType = http.DetectContentType(body)
		mediaType, _, _ = mime.ParseMediaType(contentType)
	}
	switch mediaType {
	case "text/html", "application/xhtml+xml", "text/plain", "text/markdown":
	default:
		return result, errors.New("page reader accepts HTML, Markdown and plain text")
	}
	decoded, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return result, errors.New("could not decode page text")
	}
	if mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		var truncated bool
		result.Title, result.Markdown, result.Links, truncated, err = pageMarkdown(ctx, decoded, resp.Request.URL)
		result.Truncated = result.Truncated || truncated
		if err != nil {
			return result, err
		}
	} else {
		text, err := io.ReadAll(decoded)
		if err != nil {
			return result, errors.New("could not decode page text")
		}
		result.Markdown = strings.TrimSpace(string(text))
	}
	if len(result.Markdown) > pageReadMaxMarkdown {
		result.Markdown = pageUTF8Prefix(result.Markdown, pageReadMaxMarkdown)
		result.Truncated = true
	}
	if result.Markdown == "" {
		return result, errors.New("page has no readable text")
	}
	return result, nil
}

func pageUTF8Prefix(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	for !utf8.RuneStart(value[maxBytes]) {
		maxBytes--
	}
	return value[:maxBytes]
}
