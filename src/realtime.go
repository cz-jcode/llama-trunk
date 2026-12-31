package main

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

const realtimePath = "/v1/realtime"

// Browsers cannot set Authorization on a WebSocket handshake. Consume the
// credential locally and negotiate only the public "realtime" subprotocol.
func realtimeAuth(r *http.Request) {
	if r.Header.Get("Authorization") != "" || r.Header.Get("X-Api-Key") != "" {
		return
	}
	for _, line := range r.Header.Values("Sec-WebSocket-Protocol") {
		for part := range strings.SplitSeq(line, ",") {
			p := strings.TrimSpace(part)
			if encoded, ok := strings.CutPrefix(p, "trunk-key."); ok {
				if key, err := base64.RawURLEncoding.DecodeString(encoded); err == nil {
					r.Header.Set("Authorization", "Bearer "+string(key))
				}
				return
			}
			if key, ok := strings.CutPrefix(p, "openai-insecure-api-key."); ok {
				r.Header.Set("Authorization", "Bearer "+key)
				return
			}
		}
	}
}

func (ps *ProxyServer) handleRealtime(w http.ResponseWriter, r *http.Request) {
	if !ps.cfg.forwardPathAllowed(realtimePath) {
		writeJSONError(w, 403, "realtime forwarding disabled")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSONError(w, 405, "expected GET")
		return
	}
	if !httpguts.HeaderValuesContainsToken(r.Header.Values("Connection"), "upgrade") || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.Header().Set("Upgrade", "websocket")
		writeJSONError(w, 426, "expected a WebSocket upgrade")
		return
	}
	key, err := base64.StdEncoding.DecodeString(r.Header.Get("Sec-WebSocket-Key"))
	if err != nil || len(key) != 16 || r.Header.Get("Sec-WebSocket-Version") != "13" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
		writeJSONError(w, 400, "invalid WebSocket handshake")
		return
	}
	depth := upstreamDepth(r)
	if depth >= maxNodeDepth {
		writeJSONError(w, 508, "node chain too deep")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	model := query.Get("model")
	if err != nil || len(query["model"]) != 1 || strings.TrimSpace(model) == "" || strings.HasPrefix(model, "/") || strings.HasSuffix(model, "/") {
		writeJSONError(w, 400, "expected one non-empty model query parameter")
		return
	}
	up, stripped, ok := ps.resolveNode(model)
	if !ok {
		ps.nodeError(w, model)
		return
	}
	target, err := url.Parse(strings.TrimRight(up.URL, "/") + realtimePath)
	if err != nil {
		writeJSONError(w, 502, "invalid node URL")
		return
	}
	client, err := ps.ups.clientFor(up)
	if err != nil {
		writeJSONError(w, 502, "could not configure node connection")
		return
	}
	target.RawQuery = url.Values{"model": {stripped}}.Encode()
	protocol := httpguts.HeaderValuesContainsToken(r.Header.Values("Sec-WebSocket-Protocol"), "realtime")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	timer := time.AfterFunc(30*time.Second, cancel)
	defer timer.Stop()
	// ReverseProxy tunnels upgraded connections in both directions. Rebuild
	// headers so credentials, cookies and browser origins never cross hops.
	proxy := httputil.ReverseProxy{
		Transport: client.Transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL = target
			p.Out.Host = target.Host
			h := make(http.Header)
			h.Set("Connection", "Upgrade")
			h.Set("Upgrade", "websocket")
			h.Set("X-Upstream-Depth", strconv.Itoa(depth+1))
			for _, name := range []string{"Sec-WebSocket-Key", "Sec-WebSocket-Version", "Sec-WebSocket-Extensions", "OpenAI-Beta"} {
				if value := r.Header.Get(name); value != "" {
					h.Set(name, value)
				}
			}
			if protocol {
				h.Set("Sec-WebSocket-Protocol", "realtime")
			}
			if up.APIKey != "" {
				h.Set("Authorization", "Bearer "+up.APIKey)
			}
			p.Out.Header = h
		},
		ModifyResponse: func(resp *http.Response) error {
			timer.Stop()
			for name := range resp.Header {
				if isBackendCORSHeader(name) {
					resp.Header.Del(name)
				}
			}
			resp.Header.Del("Set-Cookie")
			resp.Header.Del("Sec-WebSocket-Protocol")
			if resp.StatusCode == 101 && protocol {
				resp.Header.Set("Sec-WebSocket-Protocol", "realtime")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			writeJSONError(w, 502, "realtime node connection failed")
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}
