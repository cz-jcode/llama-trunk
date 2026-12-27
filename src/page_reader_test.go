package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type pageTestTransport func(*http.Request) (*http.Response, error)

func (transport pageTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestPageReaderRejectsNonPublicAddresses(t *testing.T) {
	for _, raw := range []string{
		"file:///tmp/file", "http://user:pass@example.com/", "http://localhost/",
		"http://example.com:8080/", "http://127.0.0.1/", "http://169.254.169.254/",
		"http://100.64.0.1/", "http://[::ffff:127.0.0.1]/", "http://[fc00::1]/",
		"http://[2002:7f00:1::1]/", "http://[64:ff9b::7f00:1]/",
	} {
		if _, err := parsePageURL(raw); err == nil {
			t.Errorf("accepted non-public URL %s", raw)
		}
	}
	for _, addr := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !isPublicPageIP(netip.MustParseAddr(addr)) {
			t.Errorf("rejected public address %s", addr)
		}
	}
}

func TestPageReaderBatchMarkdownAndRedirectPolicy(t *testing.T) {
	reader := newPageReader()
	reader.client.Transport = pageTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Errorf("outbound request carried credentials")
		}
		resp := &http.Response{StatusCode: 200, Request: req, Header: make(http.Header)}
		switch req.URL.Path {
		case "/docs":
			resp.Header.Set("Content-Type", "text/html; charset=utf-8")
			resp.Body = io.NopCloser(strings.NewReader(`<!doctype html><title>Testing</title>
				<nav>Navigation</nav><main><h1>Page heading</h1><p>Hello <a href="/reference">reference</a>.</p>
				<script>ignored</script><div hidden>also ignored</div>
				<table><tr><th>Key</th><th>Value</th></tr><tr><td>language</td><td>čeština</td></tr></table></main>`))
		case "/redirect":
			resp.StatusCode = 302
			resp.Header.Set("Location", "https://127.0.0.1/private")
			resp.Body = http.NoBody
		case "/long":
			resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
			resp.Body = io.NopCloser(strings.NewReader(strings.Repeat("č", pageReadMaxMarkdown)))
		default:
			t.Errorf("unexpected outbound request to %s", req.URL)
			resp.StatusCode = 400
			resp.Body = http.NoBody
		}
		return resp, nil
	})
	results := reader.readPages(context.Background(), []string{
		"https://example.org/docs", "http://127.0.0.1/private", "https://example.net/redirect", "https://example.org/long",
	})
	page := results[0]
	if page.Title != "Testing" || page.FinalURL != "https://example.org/docs" ||
		!strings.Contains(page.Markdown, "# Page heading") || !strings.Contains(page.Markdown, "| --- | --- |") ||
		!strings.Contains(page.Markdown, "čeština") || strings.Contains(page.Markdown, "ignored") || strings.Contains(page.Markdown, "Navigation") {
		t.Errorf("unexpected extracted page: %+v", page)
	}
	if len(page.Links) != 1 || page.Links[0].URL != "https://example.org/reference" {
		t.Errorf("relative link was not resolved: %+v", page.Links)
	}
	for _, rejected := range results[1:3] {
		if !strings.Contains(rejected.Error, "private") {
			t.Errorf("private URL was not rejected: %+v", rejected)
		}
	}
	if !results[3].Truncated || len(results[3].Markdown) > pageReadMaxMarkdown {
		t.Errorf("large response was not capped")
	}
}

func TestPageReaderRespectsCancellation(t *testing.T) {
	reader := newPageReader()
	reader.client.Transport = pageTestTransport(func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	results := reader.readPages(ctx, []string{"https://example.org/a", "https://example.net/b"})
	for _, result := range results {
		if !strings.Contains(result.Error, "timed out") {
			t.Errorf("result did not report cancellation: %+v", result)
		}
	}
}

func TestEmbeddedPageMCPTransport(t *testing.T) {
	cfg := &Config{Server: ServerConfig{Port: 1, APIKey: "test-key"}}
	ps := NewProxyServer(cfg, NewLogger(), "test")
	send := func(body, method, name, key, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://router.example/trunk/v1/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if method != "" {
			req.Header.Set("MCP-Protocol-Version", pageMCPVersion)
			req.Header.Set("Mcp-Method", method)
		}
		if name != "" {
			req.Header.Set("Mcp-Name", name)
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		ps.handle(rec, req)
		return rec
	}
	const init = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`
	if rec := send(init, "", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous MCP request returned HTTP %d", rec.Code)
	}
	if rec := send(init, "", "", "test-key", "https://other.example"); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign Origin returned HTTP %d", rec.Code)
	}
	if rec := send(init, "", "", "test-key", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "2025-11-25") {
		t.Fatalf("legacy initialization failed: %d %s", rec.Code, rec.Body)
	}
	const discover = `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	if rec := send(discover, "server/discover", "", "test-key", "https://router.example"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "supportedVersions") {
		t.Fatalf("MCP discover failed: %d %s", rec.Code, rec.Body)
	}
	const list = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	if rec := send(list, "tools/list", "", "test-key", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), pageToolName) {
		t.Fatalf("tool discovery failed: %d %s", rec.Code, rec.Body)
	}
	const tooMany = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_web_pages","arguments":{"urls":["a","b","c","d","e"]},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	if rec := send(tooMany, "tools/call", pageToolName, "test-key", ""); rec.Code != 400 || !strings.Contains(rec.Body.String(), "-32602") {
		t.Fatalf("URL cap was not applied: %d %s", rec.Code, rec.Body)
	}
	const call = `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read_web_pages","arguments":{"urls":["http://127.0.0.1/","http://[::1]/"]},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	if rec := send(call, "tools/call", "different", "test-key", ""); rec.Code != 400 || !strings.Contains(rec.Body.String(), "-32020") {
		t.Fatalf("mismatched MCP header accepted: %d %s", rec.Code, rec.Body)
	}
	rec := send(call, "tools/call", pageToolName, "test-key", "")
	var rpc struct {
		Result struct {
			Structured struct{ Pages []pageResult } `json:"structuredContent"`
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil || rec.Code != 200 || len(rpc.Result.Structured.Pages) != 2 {
		t.Fatalf("batch call failed: %d %s", rec.Code, rec.Body)
	}
	for _, result := range rpc.Result.Structured.Pages {
		if !strings.Contains(result.Error, "private") {
			t.Errorf("private page was not blocked: %+v", result)
		}
	}
	cfg.Server.PageReader = boolPtr(false)
	disabled := NewProxyServer(cfg, NewLogger(), "test")
	if rec := doReq(t, disabled, http.MethodPost, "/trunk/v1/mcp", init, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("disabled page reader returned HTTP %d", rec.Code)
	}
	cfg.Server.PageReader = nil
	cfg.Server.APIKey = ""
	withoutToken := NewProxyServer(cfg, NewLogger(), "test")
	if rec := doReq(t, withoutToken, http.MethodPost, "/trunk/v1/mcp", init, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("page reader without a token returned HTTP %d", rec.Code)
	}
	cfg.Server.PageReader = boolPtr(true)
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "requires server.api_key") {
		t.Fatalf("page reader was explicitly enabled without a token: %v", err)
	}
}
