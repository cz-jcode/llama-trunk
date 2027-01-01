package main

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ── Security policy ──────────────────────────
//
// The router is the only client of the local backend and upstreams, so it
// enforces the security policy:
//
//   - CORS is decided here; backend Access-Control-* response headers are
//     stripped so a backend cannot widen the policy.
//   - State-changing requests with a disallowed browser Origin are refused
//     (CSRF defence for /trunk/v1/load, /unload and inference).
//   - Only known inference paths are forwarded.
//   - Client tokens gate every endpoint but /health and the UI.

// defaultForwardPaths is the set of inference endpoints the router forwards.
// Everything else is rejected with 403. It covers the OpenAI-compatible
// surface and excludes administrative endpoints (/props, /slots, /tools,
// /metrics, …) that must not be reachable through the router.
var defaultForwardPaths = []string{
	realtimePath,
	"/v1/chat/completions",
	"/chat/completions",
	"/v1/completions",
	"/completions",
	"/completion",
	"/v1/embeddings",
	"/embeddings",
	"/embedding",
	"/v1/rerank",
	"/rerank",
	"/reranking",
	"/v1/reranking",
	"/v1/responses",
	"/responses",
	"/v1/messages",
	"/v1/audio/speech",
	"/v1/audio/transcriptions",
	"/audio/transcriptions",
	"/tts",
	"/infill",
	"/tokenize",
	"/detokenize",
	"/apply-template",
}

const corsAllowMethods = "GET, POST, OPTIONS"
const corsAllowHeaders = "Authorization, Content-Type, X-Api-Key"

// ── Origin allow-list ─────────────────────────

// isAllowedOrigin reports whether an Origin header value is permitted by
// server.cors_allow_origins. Entries match exactly (case-insensitive);
// "*", "none" and "localhost" are special entries.
func (c *Config) isAllowedOrigin(origin string) bool {
	if origin == "" {
		return false
	}
	for _, allowed := range c.Server.CORSAllowOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "" {
			continue
		}
		switch allowed {
		case "*":
			return true
		case "none":
			return false
		case "localhost":
			if isLocalhostOrigin(origin) {
				return true
			}
			continue
		}
		if strings.EqualFold(allowed, origin) {
			return true
		}
	}
	return false
}

func isLocalhostOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

func (c *Config) allowsAnyOrigin() bool {
	for _, allowed := range c.Server.CORSAllowOrigins {
		if strings.TrimSpace(allowed) == "*" {
			return true
		}
	}
	return false
}

// ── Forward-path allow-list ───────────────────

func (c *Config) forwardPathAllowed(path string) bool {
	allowed := defaultForwardPaths
	if len(c.Server.ForwardPaths) > 0 {
		allowed = c.Server.ForwardPaths
	}
	for _, p := range allowed {
		if strings.TrimSpace(p) == path {
			return true
		}
	}
	return false
}

// ── Middleware ────────────────────────────────

// applyCORS sets CORS response headers. It returns true when the request
// was an OPTIONS preflight that has been fully answered.
func (ps *ProxyServer) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	allowed := ps.cfg.isAllowedOrigin(origin)
	w.Header().Add("Vary", "Origin")

	if r.Method != http.MethodOptions {
		if allowed {
			ps.setCORSOrigin(w, origin)
		}
		return false
	}

	w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
	w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
	w.Header().Set("Access-Control-Max-Age", strconv.Itoa(ps.cfg.Server.CORSPreflightMaxAge))

	if allowed {
		ps.setCORSOrigin(w, origin)
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	if origin != "" {
		writeJSONError(w, http.StatusForbidden,
			fmt.Sprintf("origin %q is not allowed; add it to server.cors_allow_origins", origin))
		return true
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

func (ps *ProxyServer) setCORSOrigin(w http.ResponseWriter, origin string) {
	if ps.cfg.allowsAnyOrigin() && !ps.cfg.Server.CORSAllowCredentials {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	if ps.cfg.Server.CORSAllowCredentials {
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	}
}

// checkOrigin rejects state-changing requests from a disallowed browser
// origin (CSRF defence); origin-less server-to-server clients pass.
func (ps *ProxyServer) checkOrigin(w http.ResponseWriter, r *http.Request) bool {
	switch r.Method {
	case http.MethodGet:
		if r.URL.Path != realtimePath {
			return true
		}
		if r.TLS == nil && ps.uiEnabled() && strings.EqualFold(r.Header.Get("Origin"), "http://"+r.Host) {
			return true
		}
	case http.MethodHead, http.MethodOptions:
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if ps.cfg.isAllowedOrigin(origin) {
		return true
	}
	if r.TLS != nil && len(ps.chatHTML) != 0 && strings.EqualFold(origin, "https://"+r.Host) {
		return true
	}
	writeJSONError(w, http.StatusForbidden,
		fmt.Sprintf("origin %q is not allowed; add it to server.cors_allow_origins", origin))
	return false
}

// authenticate accepts any configured client token. Every endpoint except the
// health probe and the UI requires it.
func (ps *ProxyServer) authenticate(w http.ResponseWriter, r *http.Request) bool {
	server := &ps.cfg.Server
	if !server.hasClientKeys() {
		return true
	}
	switch r.URL.Path {
	case "/", "/health":
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/chat/") {
		return true // UI assets are public when the UI is on
	}
	if tokenMatches(r, server.APIKey) {
		return true
	}
	for _, client := range server.APIKeys {
		if tokenMatches(r, client.Key) {
			return true
		}
	}
	// Node-UI tabs cannot send headers; they carry an opaque session cookie
	// minted by /trunk/v1/ui-session. Nothing else accepts it.
	if strings.HasPrefix(r.URL.Path, nodeUIPrefix) {
		if cookie, err := r.Cookie(uiSessionCookie); err == nil && ps.validUISession(cookie.Value) {
			return true
		}
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="llama-trunk"`)
	writeJSONError(w, http.StatusUnauthorized, "missing or invalid API key")
	return false
}

func tokenMatches(r *http.Request, expected string) bool {
	presented := ""
	if h := r.Header.Get("Authorization"); h != "" {
		presented = strings.TrimSpace(h)
		if len(presented) >= 7 && strings.EqualFold(presented[:7], "Bearer ") {
			presented = strings.TrimSpace(presented[7:])
		}
	} else if h := r.Header.Get("X-Api-Key"); h != "" {
		presented = strings.TrimSpace(h)
	}
	return tokenValueMatches(presented, expected)
}

func tokenValueMatches(presented, expected string) bool {
	return presented != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) == 1
}

// isBackendCORSHeader reports whether a response header is a CORS header
// the backend added; the router strips these so the backend cannot widen
// or contradict the router's policy.
func isBackendCORSHeader(header string) bool {
	return strings.HasPrefix(strings.ToLower(header), "access-control-")
}
