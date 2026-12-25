package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

// baseCfg wires a home backend (gateway) + one plain v1 upstream node and
// returns a proxy plus the node URLs.
func baseCfg(t *testing.T) (*Config, string, string) {
	t.Helper()
	local := fakeNode(t, "local-model", true)
	up := fakeNode(t, "up-model", false)
	t.Cleanup(local.Close)
	t.Cleanup(up.Close)
	cfg := &Config{
		Server:   ServerConfig{Port: 1, APIKey: "tok"},
		Topology: "test",
		Default:  &UpstreamConfig{Name: "default", URL: local.URL, APIKey: "lk"},
		Nodes:    []UpstreamConfig{{Name: "up", URL: up.URL}},
	}
	return cfg, local.URL, up.URL
}

func TestCatalogMergeAndKind(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	rec := doReq(t, ps, http.MethodGet, "/v1/models", "", map[string]string{"Authorization": "Bearer tok"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var cat struct {
		Data []map[string]any `json:"data"`
	}
	json.Unmarshal(rec.Body.Bytes(), &cat)
	ids := map[string]map[string]any{}
	for _, m := range cat.Data {
		ids[m["id"].(string)] = m
	}
	home, ok := ids["local-model"]
	if !ok {
		t.Fatalf("home model missing (bare): %s", rec.Body.String())
	}
	if home["via"] != "default" {
		t.Errorf("home via = %v", home["via"])
	}
	if home["kind"] != "gateway" {
		t.Errorf("home kind = %v, want gateway", home["kind"])
	}
	upEntry, ok := ids["up/up-model"]
	if !ok {
		t.Fatalf("prefixed upstream model missing: %s", rec.Body.String())
	}
	if upEntry["kind"] != "v1" {
		t.Errorf("upstream kind = %v, want v1", upEntry["kind"])
	}
}

func TestAuthGatesAndUIFree(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	if rec := doReq(t, ps, http.MethodGet, "/health", "", nil); rec.Code != http.StatusOK {
		t.Errorf("health = %d", rec.Code)
	}
	if rec := doReq(t, ps, http.MethodGet, "/v1/models", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("models without token = %d, want 401", rec.Code)
	}
}

func TestInferenceRouting(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	h := map[string]string{"Authorization": "Bearer tok", "Content-Type": "application/json"}
	// bare id → home backend
	rec := doReq(t, ps, http.MethodPost, "/v1/chat/completions", `{"model":"local-model"}`, h)
	var echoed map[string]any
	json.Unmarshal(rec.Body.Bytes(), &echoed)
	if echoed["echoed_model"] != "local-model" {
		t.Errorf("local forward model = %v", echoed["echoed_model"])
	}
	// upstream model → prefix stripped
	rec2 := doReq(t, ps, http.MethodPost, "/v1/chat/completions", `{"model":"up/up-model"}`, h)
	var echoed2 map[string]any
	json.Unmarshal(rec2.Body.Bytes(), &echoed2)
	if echoed2["echoed_model"] != "up-model" {
		t.Errorf("upstream forward model = %v", echoed2["echoed_model"])
	}
	// unknown node → 400
	if rec4 := doReq(t, ps, http.MethodPost, "/v1/chat/completions", `{"model":"nope/x"}`, h); rec4.Code != http.StatusBadRequest {
		t.Errorf("unknown node = %d", rec4.Code)
	}
}

func TestTrunkStatusAndTopology(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	cfg.Description = "test setup"
	ps := newTestProxy(t, cfg)
	h := map[string]string{"Authorization": "Bearer tok"}
	rec := doReq(t, ps, http.MethodGet, "/trunk/v1/status", "", h)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var st map[string]any
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st["name"] != "llama-trunk" || st["description"] != "test setup" || st["topology"] != "test" {
		t.Errorf("status = %v", st)
	}
	if nodes, ok := st["nodes"].([]any); !ok || len(nodes) != 1 {
		t.Errorf("nodes = %v", st["nodes"])
	}
	if _, ok := st["default"].(map[string]any); !ok {
		t.Errorf("missing local in status")
	}
	rec2 := doReq(t, ps, http.MethodGet, "/trunk/v1/topology", "", h)
	var topo map[string]any
	json.Unmarshal(rec2.Body.Bytes(), &topo)
	ups, _ := topo["upstreams"].([]any)
	if len(ups) != 1 {
		t.Fatalf("upstreams = %v", topo["upstreams"])
	}
	up := ups[0].(map[string]any)
	if up["kind"] != "v1" || up["error"] != nil {
		t.Errorf("v1 node topology = %v", up)
	}
}

func TestUIToggle(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	cfg.UI = UIConfig{Enabled: boolPtr(true), HTML: "/nonexistent/chat.html"}
	ps := newTestProxy(t, cfg)
	if ps.uiEnabled() {
		t.Error("uiEnabled should be false without chatHTML")
	}
	cfg.UI.Enabled = boolPtr(false)
	ps2 := newTestProxy(t, cfg)
	if ps2.uiEnabled() {
		t.Error("uiEnabled should respect enabled=false")
	}
}

func TestForwardPathAllowList(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	h := map[string]string{"Authorization": "Bearer tok", "Content-Type": "application/json"}
	if rec := doReq(t, ps, http.MethodPost, "/props", `{"model":"local-model"}`, h); rec.Code != http.StatusForbidden {
		t.Errorf("/props = %d, want 403", rec.Code)
	}
}

func TestRemoteHome(t *testing.T) {
	if v := remoteHome(map[string]any{"default": "d"}); v != "d" {
		t.Errorf("default = %v", v)
	}
	if v := remoteHome(map[string]any{"local": "l"}); v != "l" {
		t.Errorf("local = %v", v)
	}
	// A trunk reports "default"; prefer it over a stale "local".
	if v := remoteHome(map[string]any{"default": "d", "local": "l"}); v != "d" {
		t.Errorf("both = %v", v)
	}
}

func TestDepthLimit(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	ctx := context.Background()
	up := &UpstreamConfig{Name: "x", URL: "http://unused"}
	if _, _, e := ps.ups.Models(ctx, up, maxNodeDepth); e == "" {
		t.Error("Models past depth cap should error")
	}
	if _, e := ps.ups.Topology(ctx, up, maxNodeDepth); e == "" {
		t.Error("Topology past depth cap should error")
	}
}
