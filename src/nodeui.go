package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// nodeUIPrefix proxies a node's own web UI under the trunk management
// surface. The chat panel opens it in a new tab. The client token never
// rides in the URL and never reaches the browser in the new mechanism:
// an authenticated fetch against /trunk/v1/ui-session mints an opaque,
// HttpOnly, path-scoped session cookie, and the tab authenticates with it.
// The node's own credentials stay the user's business — a hop swaps in the
// node's configured key when there is one, and otherwise passes the
// browser's own Authorization through untouched.
const nodeUIPrefix = "/trunk/v1/ui/"
const uiSessionCookie = "trunk_ui_sid"
const uiSessionTTL = 12 * time.Hour

// Root-relative references: an attribute value or JS string starting with a
// single or double quote, or a CSS url(. The next character must be able to
// start a path, which keeps protocol-relative "//", JS regex literals like
// replace(/re/) and an attribute value closed right before a self-closing
// tag ("... />") untouched. Backticks are deliberately not matched: a
// closing backtick followed by / (a template or regex literal ending in `/g)
// is far more common than a template literal starting with a bare root path.
var uiPathStart = `[A-Za-z0-9._~#?%]`
var uiRootRef = regexp.MustCompile(`(["'])/(` + uiPathStart + `)`)
var uiCSSRef = regexp.MustCompile(`(url\()/(` + uiPathStart + `)`)

func uiPrefixFor(name string) string { return nodeUIPrefix + name }

// isRewriteText reports whether a response may carry root-relative URLs.
func isRewriteText(contentType string) bool {
	return strings.Contains(contentType, "text/html") ||
		strings.Contains(contentType, "javascript") ||
		strings.Contains(contentType, "ecmascript") ||
		strings.Contains(contentType, "text/css")
}

// rewriteUIRoots points root-relative URLs at the node's proxy prefix so the
// proxied UI keeps loading its assets and APIs through the same prefix.
func rewriteUIRoots(body []byte, prefix string) []byte {
	p := strings.ReplaceAll(prefix, "$", "$$")
	body = uiRootRef.ReplaceAll(body, []byte("$1"+p+"/$2"))
	return uiCSSRef.ReplaceAll(body, []byte("$1"+p+"/$2"))
}

// rewriteCookiePath scopes a node session cookie to the node's prefix: two
// proxied nodes on one trunk origin must not share cookie names, and the
// cookie must not leak to the chat UI.
func rewriteCookiePath(value, prefix string) string {
	fields := strings.Split(value, ";")
	hasPath := false
	for i, f := range fields {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(f)), "path") && strings.Contains(f, "=") {
			hasPath = true
			fields[i] = "Path=" + prefix
		}
	}
	if !hasPath {
		fields = append(fields, "Path="+prefix)
	}
	return strings.Join(fields, "; ")
}

// handleUISession mints the tab session for an authenticated caller.
func (ps *ProxyServer) handleUISession(w http.ResponseWriter, r *http.Request) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not mint a session")
		return
	}
	sid := hex.EncodeToString(buf)
	now := time.Now()
	ps.uiMu.Lock()
	for s, exp := range ps.uiSessions {
		if exp.Before(now) {
			delete(ps.uiSessions, s)
		}
	}
	ps.uiSessions[sid] = now.Add(uiSessionTTL)
	ps.uiMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     uiSessionCookie,
		Value:    sid,
		Path:     nodeUIPrefix,
		HttpOnly: true,
		// The node-UI tab needs TLS; a plaintext LAN deployment simply has
		// no node-UI tab (the cookie would be refused).
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

// validUISession reports whether a cookie session is alive; using it slides
// the expiry, like the other session cookies in this ecosystem.
func (ps *ProxyServer) validUISession(sid string) bool {
	ps.uiMu.Lock()
	defer ps.uiMu.Unlock()
	exp, ok := ps.uiSessions[sid]
	if !ok || time.Now().After(exp) {
		delete(ps.uiSessions, sid)
		return false
	}
	ps.uiSessions[sid] = time.Now().Add(uiSessionTTL)
	return true
}

// homeUIName keeps the home UI reachable even with a node named "default".
func (ps *ProxyServer) homeUIName() string {
	name := "default"
	for ps.ups.find(name) != nil {
		name = "_" + name
	}
	return name
}

// handleNodeUI serves /trunk/v1/ui/<name>/<path…> for a node's own UI.
func (ps *ProxyServer) handleNodeUI(w http.ResponseWriter, r *http.Request, rest string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "node UI proxy accepts GET, HEAD and POST")
		return
	}
	name, path, _ := strings.Cut(rest, "/")
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "missing node name in node UI proxy")
		return
	}
	senderDepth := upstreamDepth(r)
	if senderDepth+1 > maxNodeDepth {
		writeJSONError(w, http.StatusForbidden, fmt.Sprintf("node chain too deep (max %d)", maxNodeDepth))
		return
	}
	nodePath := "/" + path
	up := ps.ups.find(name)
	if up == nil && ps.cfg.Default != nil && name == ps.homeUIName() {
		up = ps.cfg.Default
	}
	if up == nil {
		// The node may live behind a chained trunk: locate it through the tree.
		up, nodePath = ps.chainNodeUI(r, name, path, senderDepth)
		if up == nil {
			writeJSONError(w, http.StatusNotFound, "unknown node "+strconv.Quote(name))
			return
		}
	}
	ps.forwardNodeUI(w, r, up, nodePath, senderDepth)
}

// chainNodeUI finds a configured upstream whose topology lists `name`. The
// request is re-emitted to that upstream under the same prefix; it resolves
// the node one level down.
func (ps *ProxyServer) chainNodeUI(r *http.Request, name, path string, senderDepth int) (*UpstreamConfig, string) {
	for i := range ps.cfg.Nodes {
		up := &ps.cfg.Nodes[i]
		remote, err := ps.ups.Topology(r.Context(), up, senderDepth)
		if err != "" {
			continue
		}
		list, _ := remote["upstreams"].([]any)
		for _, entry := range list {
			m, _ := entry.(map[string]any)
			if n, _ := m["name"].(string); n == name {
				return up, nodeUIPrefix + name + "/" + path
			}
		}
	}
	return nil, ""
}

// forwardNodeUI proxies one request to the node's UI, stripping the prefix on
// the way out and rewriting root-relative URLs (and cookie paths) back to the
// prefix on the way in.
func (ps *ProxyServer) forwardNodeUI(w http.ResponseWriter, r *http.Request, up *UpstreamConfig, nodePath string, senderDepth int) {
	req, err := newUIProxyRequest(r, up, nodePath, senderDepth)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	client, err := ps.ups.clientFor(up)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "node "+up.Name+": "+err.Error())
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "node "+up.Name+": "+err.Error())
		return
	}
	defer resp.Body.Close()
	name := up.Name
	if up == ps.cfg.Default {
		name = ps.homeUIName()
	}
	copyUIResponse(w, resp, uiPrefixFor(name))
}

// newUIProxyRequest builds the hop: body, target and filtered headers. Origin
// and Referer are browser-only (a chained router would CSRF-check the
// client's origin) and the session cookie must never travel on. With a node
// key the hop replaces the browser's credential; without one the browser's
// own key passes through untouched.
func newUIProxyRequest(r *http.Request, up *UpstreamConfig, nodePath string, senderDepth int) (*http.Request, error) {
	var bodyBytes []byte
	if r.Body != nil {
		b, err := readAllSized(r.Body, r.ContentLength)
		if err != nil {
			return nil, err
		}
		bodyBytes = b
	}
	target := strings.TrimRight(up.URL, "/") + nodePath
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	for name, values := range r.Header {
		lower := strings.ToLower(name)
		if isHopByHop(lower) || lower == "cookie" || lower == "host" ||
			lower == "origin" || lower == "referer" {
			continue
		}
		if (lower == "authorization" || lower == "x-api-key") && up.APIKey != "" {
			continue
		}
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	if up.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+up.APIKey)
	}
	req.Header.Set("X-Upstream-Depth", strconv.Itoa(senderDepth+1))
	return req, nil
}

// copyUIResponse relays a node response, scoping root-relative Location and
// the node's session cookie to the proxy prefix.
//
// The node's Content-Security-Policy is dropped: it is written for the node's
// own origin, and the root-relative URL rewrite changes inline scripts and
// hashed assets, so its sha256 script hashes no longer match and the browser
// would block every script (a blank page). The proxied UI is the user's own
// node infrastructure and shares the trunk origin either way; the trunk keeps
// its own CSP for its own chat UI.
func copyUIResponse(w http.ResponseWriter, resp *http.Response, prefix string) {
	for name, values := range resp.Header {
		if isHopByHop(name) || isBackendCORSHeader(name) ||
			strings.EqualFold(name, "Content-Security-Policy") ||
			strings.EqualFold(name, "Content-Security-Policy-Report-Only") {
			continue
		}
		switch {
		case strings.EqualFold(name, "Location"):
			for _, v := range values {
				if strings.HasPrefix(v, "/") {
					v = prefix + v
				}
				w.Header().Add(name, v)
			}
		case strings.EqualFold(name, "Set-Cookie"):
			for _, v := range values {
				w.Header().Add(name, rewriteCookiePath(v, prefix))
			}
		default:
			for _, v := range values {
				w.Header().Add(name, v)
			}
		}
	}
	writeUIBody(w, resp, prefix)
}

// writeUIBody rewrites root-relative URLs in HTML/JS/CSS text; node JSON
// payloads are data and stream through untouched.
func writeUIBody(w http.ResponseWriter, resp *http.Response, prefix string) {
	if isRewriteText(resp.Header.Get("Content-Type")) {
		page, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil {
			return
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(rewriteUIRoots(page, prefix))
		return
	}
	w.WriteHeader(resp.StatusCode)
	flusher, ok := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if ok {
				flusher.Flush()
			}
		}
		if readErr != nil {
			return
		}
	}
}
