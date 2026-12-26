package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── Node chaining ────────────────────────────
//
// A node is the local backend (the switch) or a chained upstream: its
// models are listed with a "<name>/" prefix (the local backend is
// unprefixed) and requests for them are proxied through the router. The
// router never manages model lifecycle; it forwards. Nodes are auto-
// detected as a gateway (answers /v1/topology, catalog carries status) or
// a plain v1 server; both are proxied the same way and gateway-only
// surfaces degrade to what the node answers instead of erroring.

type upstreamCacheEntry struct {
	at     time.Time
	models []map[string]any
	kind   string // "gateway" or "v1"
	err    string
}

type UpstreamManager struct {
	cfg     *Config
	client  *http.Client
	mu      sync.Mutex
	cache   map[string]upstreamCacheEntry
	clients map[string]*http.Client // per-node TLS clients (insecure / ca_file)
}

func NewUpstreamManager(cfg *Config) *UpstreamManager {
	return &UpstreamManager{
		cfg: cfg,
		// No timeout: responses can stream for minutes.
		client: &http.Client{Timeout: 0, Transport: backendTransport()},
		cache:  map[string]upstreamCacheEntry{},
	}
}

func backendTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 0, // streaming
	}
}

// loadCARoots builds the trust pool for a ca_file: system roots plus the
// bundle's certificates. A private CA only adds trust, never replaces the
// public roots.
func loadCARoots(caFile string) (*x509.CertPool, error) {
	data, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("ca_file %s: %w", caFile, err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("ca_file %s contains no PEM certificates", caFile)
	}
	return pool, nil
}

// clientFor returns the node's client. Insecure nodes skip certificate
// verification; ca_file nodes verify against system roots plus the bundle.
// Cached per node name.
func (um *UpstreamManager) clientFor(up *UpstreamConfig) (*http.Client, error) {
	if !up.Insecure && up.CAFile == "" {
		return um.client, nil
	}
	um.mu.Lock()
	defer um.mu.Unlock()
	if um.clients == nil {
		um.clients = map[string]*http.Client{}
	}
	if c, ok := um.clients[up.Name]; ok {
		return c, nil
	}
	tlsCfg := &tls.Config{}
	if up.Insecure {
		tlsCfg.InsecureSkipVerify = true
	} else {
		pool, err := loadCARoots(up.CAFile)
		if err != nil {
			return nil, err
		}
		tlsCfg.RootCAs = pool
	}
	transport := backendTransport()
	transport.TLSClientConfig = tlsCfg
	c := &http.Client{Timeout: 0, Transport: transport}
	um.clients[up.Name] = c
	return c, nil
}

func (um *UpstreamManager) find(name string) *UpstreamConfig {
	for i := range um.cfg.Nodes {
		if um.cfg.Nodes[i].Name == name {
			return &um.cfg.Nodes[i]
		}
	}
	return nil
}

// maxNodeDepth bounds the chain: a cycle would otherwise recurse through
// catalog fetches forever. Each hop announces its depth in
// X-Upstream-Depth; past the cap a node serves its local catalog only.
const maxNodeDepth = 6

// Models returns a node's catalog and its detected kind, cached for
// cache_seconds (default 5). The last return value is a human-readable
// error; on error the list is empty. The node's timeout covers the catalog
// request and any follow-up topology or readiness probes.
func (um *UpstreamManager) Models(ctx context.Context, up *UpstreamConfig, senderDepth int) ([]map[string]any, string, string) {
	if senderDepth+1 > maxNodeDepth {
		return nil, "", fmt.Sprintf("node chain too deep (max %d)", maxNodeDepth)
	}
	ttl := up.CacheSeconds
	if ttl <= 0 {
		ttl = 5
	}
	um.mu.Lock()
	entry, ok := um.cache[up.Name]
	um.mu.Unlock()
	if ok && time.Since(entry.at) < time.Duration(ttl)*time.Second {
		return entry.models, entry.kind, entry.err
	}
	timeout := up.TimeoutSeconds
	if timeout <= 0 {
		timeout = 5
	}
	fetchCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, strings.TrimRight(up.URL, "/")+"/v1/models", nil)
	if err != nil {
		um.store(up.Name, nil, "", err.Error())
		return nil, "", err.Error()
	}
	if up.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+up.APIKey)
	}
	req.Header.Set("X-Upstream-Depth", strconv.Itoa(senderDepth+1))
	client, err := um.clientFor(up)
	if err != nil {
		um.store(up.Name, nil, "", err.Error())
		return nil, "", err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		um.store(up.Name, nil, "", err.Error())
		return nil, "", err.Error()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		um.store(up.Name, nil, "", err.Error())
		return nil, "", err.Error()
	}
	if resp.StatusCode != http.StatusOK {
		um.store(up.Name, nil, "", fmt.Sprintf("HTTP %d", resp.StatusCode))
		return nil, "", fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		um.store(up.Name, nil, "", "bad catalog JSON")
		return nil, "", "bad catalog JSON"
	}
	kind := um.detectKind(fetchCtx, up, senderDepth, parsed.Data)
	if kind == "v1" && up.Exec.set() && strings.EqualFold(resp.Header.Get("Server"), "llama.cpp") && len(parsed.Data) == 1 {
		model := parsed.Data[0]
		// In single-model llama.cpp, populated meta describes the direct
		// model. Its /health reports when the model is loaded and ready.
		// The multi-model router supplies its own per-model status.
		if meta, ok := model["meta"].(map[string]any); ok && len(meta) != 0 && model["status"] == nil {
			health, hit, _ := um.fetchNodeObject(fetchCtx, up, senderDepth, "/health")
			if hit && health["status"] == "ok" {
				model["status"] = map[string]any{"value": "loaded"}
			}
		}
	}
	um.store(up.Name, parsed.Data, kind, "")
	return parsed.Data, kind, ""
}

// detectKind classifies a node from its catalog: gateway entries carry a
// "via" marker or an object status; a plain v1 server has neither, so it
// asks /v1/topology directly (a gateway answers, anything else is plain).
func (um *UpstreamManager) detectKind(ctx context.Context, up *UpstreamConfig, senderDepth int, models []map[string]any) string {
	for _, m := range models {
		if _, ok := m["via"].(string); ok {
			return "gateway"
		}
		if _, ok := m["status"].(map[string]any); ok {
			return "gateway"
		}
	}
	remote, err := um.Topology(ctx, up, senderDepth)
	if err != "" {
		return "v1"
	}
	if _, ok := remote["node"].(map[string]any); ok {
		return "gateway"
	}
	return "v1"
}

// Topology fetches one level of a node's topology tree. Never cached.
// Gateways expose it at different paths: llama-switch at /v1/topology,
// llama-trunk at /trunk/v1/topology. Both are tried; a node answering
// neither (404/405/403) is plain v1, so the call succeeds with
// {"kind": "v1"} instead of an error.
func (um *UpstreamManager) Topology(ctx context.Context, up *UpstreamConfig, senderDepth int) (map[string]any, string) {
	if senderDepth+1 > maxNodeDepth {
		return nil, fmt.Sprintf("node chain too deep (max %d)", maxNodeDepth)
	}
	for _, path := range []string{"/v1/topology", "/trunk/v1/topology"} {
		parsed, hit, err := um.fetchNodeObject(ctx, up, senderDepth, path)
		if err != "" {
			return nil, err
		}
		if hit {
			return parsed, ""
		}
	}
	return map[string]any{"kind": "v1"}, ""
}

// fetchNodeObject GETs a JSON object from a node. Unsupported endpoints
// (404/405/403) return hit=false without an error.
func (um *UpstreamManager) fetchNodeObject(ctx context.Context, up *UpstreamConfig, senderDepth int, path string) (map[string]any, bool, string) {
	fetchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, strings.TrimRight(up.URL, "/")+path, nil)
	if err != nil {
		return nil, false, err.Error()
	}
	if up.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+up.APIKey)
	}
	req.Header.Set("X-Upstream-Depth", strconv.Itoa(senderDepth+1))
	client, err := um.clientFor(up)
	if err != nil {
		return nil, false, err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return nil, false, err.Error()
		}
		var parsed map[string]any
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, false, fmt.Sprintf("bad JSON from %s", path)
		}
		return parsed, true, ""
	}
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusForbidden:
		return nil, false, ""
	default:
		return nil, false, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
}

func (um *UpstreamManager) store(name string, models []map[string]any, kind, errMsg string) {
	um.mu.Lock()
	um.cache[name] = upstreamCacheEntry{at: time.Now(), models: models, kind: kind, err: errMsg}
	um.mu.Unlock()
}

// Forward proxies one request to a node. strippedModel is the model name
// with this node's prefix removed (chains unwrap one level per hop; the
// local backend passes the model unchanged). The client's credential is
// replaced by the node's key. Responses stream back byte for byte.
func (um *UpstreamManager) Forward(w http.ResponseWriter, r *http.Request, up *UpstreamConfig, body []byte, strippedModel string) {
	if strippedModel != "" && len(body) > 0 {
		var parsed map[string]any
		if err := json.Unmarshal(body, &parsed); err == nil {
			parsed["model"] = strippedModel
			if rewritten, err := json.Marshal(parsed); err == nil {
				body = rewritten
			}
		}
	}
	url := strings.TrimRight(up.URL, "/") + r.URL.Path
	if r.URL.RawQuery != "" {
		url += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, url, bytes.NewReader(body))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	for name, values := range r.Header {
		// Origin/Referer are browser-only: a chained router would run its own
		// CSRF check against the *client's* origin and reject the hop.
		if isHopByHop(name) || strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "X-Api-Key") ||
			strings.EqualFold(name, "Host") ||
			strings.EqualFold(name, "Origin") || strings.EqualFold(name, "Referer") {
			continue
		}
		for _, v := range values {
			req.Header.Add(name, v)
		}
	}
	if up.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+up.APIKey)
	}
	client, err := um.clientFor(up)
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
	for name, values := range resp.Header {
		if isHopByHop(name) || isBackendCORSHeader(name) {
			continue
		}
		for _, v := range values {
			w.Header().Add(name, v)
		}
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
