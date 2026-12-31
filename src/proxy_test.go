package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestCatalogShowsReadySingleModelExec(t *testing.T) {
	for _, tc := range []struct {
		name       string
		catalog    string
		health     int
		supervised bool
		wantLoaded bool
	}{
		{"ready", `{"data":[{"id":"model","meta":{"n_ctx":2048}}]}`, http.StatusOK, true, true},
		{"still loading", `{"data":[{"id":"model","meta":{"n_ctx":2048}}]}`, http.StatusServiceUnavailable, true, false},
		{"remote node", `{"data":[{"id":"model","meta":{"n_ctx":2048}}]}`, http.StatusOK, false, false},
		{"multiple models", `{"data":[{"id":"model","meta":{"n_ctx":2048}},{"id":"other"}]}`, http.StatusOK, true, false},
		{"explicit unloaded status", `{"data":[{"id":"model","meta":{"n_ctx":2048},"status":{"value":"unloaded"}}]}`, http.StatusOK, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Server", "llama.cpp")
				switch r.URL.Path {
				case "/v1/models":
					_, _ = w.Write([]byte(tc.catalog))
				case "/health":
					w.WriteHeader(tc.health)
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer backend.Close()
			node := UpstreamConfig{Name: "local", URL: backend.URL}
			if tc.supervised {
				node.Exec = ExecSpec{Args: []string{"unused"}}
			}
			ps := newTestProxy(t, &Config{Server: ServerConfig{Port: 1}, Nodes: []UpstreamConfig{node}})
			rec := doReq(t, ps, http.MethodGet, "/v1/models", "", nil)
			var catalog struct {
				Data []struct {
					ID     string
					Status struct{ Value string }
				}
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
				t.Fatal(err)
			}
			if len(catalog.Data) == 0 || catalog.Data[0].ID != "local/model" ||
				(catalog.Data[0].Status.Value == "loaded") != tc.wantLoaded {
				t.Fatalf("unexpected catalog: %s", rec.Body.String())
			}
			loaded := doReq(t, ps, http.MethodGet, "/trunk/v1/loaded", "", nil)
			if bytes.Contains(loaded.Body.Bytes(), []byte(`"local/model"`)) != tc.wantLoaded {
				t.Fatalf("unexpected loaded models: %s", loaded.Body.String())
			}
		})
	}
}

func TestCatalogFetchesNodesConcurrently(t *testing.T) {
	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	overlapped := make(chan struct{})
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(firstStarted)
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-secondStarted:
			close(overlapped)
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failing.Close()
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-firstStarted:
			close(secondStarted)
			_, _ = w.Write([]byte(`{"data":[{"id":"model","via":"default"}]}`))
		case <-r.Context().Done():
		}
	}))
	defer healthy.Close()
	ps := newTestProxy(t, &Config{
		Server: ServerConfig{Port: 1},
		Nodes: []UpstreamConfig{
			{Name: "failing", URL: failing.URL, TimeoutSeconds: 2},
			{Name: "healthy", URL: healthy.URL},
		},
	})
	rec := doReq(t, ps, http.MethodGet, "/v1/models", "", nil)
	select {
	case <-overlapped:
	default:
		t.Fatal("the failing node timed out before the healthy node was queried")
	}
	var catalog struct {
		Data []struct{ ID string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(catalog.Data) != 1 || catalog.Data[0].ID != "healthy/model" {
		t.Fatalf("unexpected catalog: HTTP %d, %s", rec.Code, rec.Body.String())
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

func TestMultipartTranscriptionRouting(t *testing.T) {
	audio := []byte{0x00, 0x7f, 0xff, '\r', '\n'}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("backend could not parse multipart request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if got := r.FormValue("model"); got != "transcriber" {
			t.Errorf("backend model = %q, want transcriber", got)
		}
		if got := r.FormValue("language"); got != "en" {
			t.Errorf("backend language = %q, want en", got)
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Errorf("backend could not read audio file: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		got, err := io.ReadAll(file)
		if err != nil || !bytes.Equal(got, audio) || header.Filename != "audio.wav" {
			t.Errorf("backend received unexpected audio upload: filename %q, bytes %x, error %v", header.Filename, got, err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()

	child := newTestProxy(t, &Config{
		Server: ServerConfig{Port: 1},
		Nodes:  []UpstreamConfig{{Name: "audio", URL: backend.URL}},
	})
	childServer := httptest.NewServer(http.HandlerFunc(child.handle))
	defer childServer.Close()
	router := newTestProxy(t, &Config{
		Server:  ServerConfig{Port: 1},
		Default: &UpstreamConfig{URL: backend.URL},
		Nodes:   []UpstreamConfig{{Name: "child", URL: childServer.URL}},
	})

	for _, tc := range []struct {
		path  string
		model string
		want  int
	}{
		{"/v1/audio/transcriptions", "transcriber", http.StatusNoContent},
		{"/audio/transcriptions", "child/audio/transcriber", http.StatusNoContent},
		{"/v1/audio/transcriptions", "", http.StatusBadRequest},
	} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		file, err := writer.CreateFormFile("file", "audio.wav")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(audio); err != nil {
			t.Fatal(err)
		}
		if err := writer.WriteField("language", "en"); err != nil {
			t.Fatal(err)
		}
		if tc.model != "" {
			if err := writer.WriteField("model", tc.model); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		rec := doReq(t, router, http.MethodPost, tc.path, body.String(), map[string]string{
			"Content-Type": writer.FormDataContentType(),
		})
		if rec.Code != tc.want {
			t.Errorf("%s model %q: got HTTP %d, want %d: %s", tc.path, tc.model, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestForwardReplacesClientCredentials(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  string
		want string
	}{
		{name: "with upstream key", key: "backend-token", want: "Bearer backend-token"},
		{name: "without upstream key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if len(r.Header.Values("X-Api-Key")) != 0 || r.Header.Get("Authorization") != tc.want {
					t.Error("upstream received unexpected authentication headers")
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer node.Close()
			ps := newTestProxy(t, &Config{
				Server: ServerConfig{Port: 1, APIKey: "client-token"},
				Nodes:  []UpstreamConfig{{Name: "up", URL: node.URL, APIKey: tc.key}},
			})
			rec := doReq(t, ps, http.MethodPost, "/v1/chat/completions",
				`{"model":"up/model"}`, map[string]string{"X-Api-Key": "client-token"})
			if rec.Code != http.StatusNoContent {
				t.Fatalf("unexpected status: HTTP %d, %s", rec.Code, rec.Body.String())
			}
		})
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

func TestLogsRequireTopologyOptIn(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/logs" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: \"test log\"\n\n"))
	}))
	defer backend.Close()

	for _, tc := range []struct {
		name    string
		enabled bool
		token   string
		want    int
	}{
		{name: "disabled", token: "secret", want: http.StatusNotFound},
		{name: "enabled without token", enabled: true, want: http.StatusUnauthorized},
		{name: "enabled with token", enabled: true, token: "secret", want: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ps := newTestProxy(t, &Config{
				Server:     ServerConfig{Port: 1, APIKey: "secret"},
				Default:    &UpstreamConfig{URL: backend.URL},
				ExportLogs: tc.enabled,
			})
			req := httptest.NewRequest(http.MethodGet, "/trunk/v1/logs", nil)
			req.RemoteAddr = "127.0.0.1:12345"
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			ps.handle(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("got HTTP %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusOK && rec.Body.String() != "data: \"test log\"\n\n" {
				t.Fatalf("unexpected log stream: %q", rec.Body.String())
			}
		})
	}
}

func TestChatTranscriptionModelAttribute(t *testing.T) {
	cfg := &Config{
		Server:  ServerConfig{Port: 1},
		Default: &UpstreamConfig{URL: "http://unused"},
	}
	ps := newTestProxy(t, cfg)
	const chat = "../chat/chat.html"
	if err := ps.loadChatHTML(chat); err != nil {
		t.Fatal(err)
	}
	before := doReq(t, ps, http.MethodGet, "/", "", nil)
	if !bytes.Contains(before.Body.Bytes(), []byte(`<body data-transcription-model="">`)) {
		t.Fatal("expected an empty transcription model by default")
	}
	cfg.UI.TranscriptionModel = ` speech/model"&< `
	if err := ps.loadChatHTML(chat); err != nil {
		t.Fatal(err)
	}
	after := doReq(t, ps, http.MethodGet, "/", "", nil)
	if !bytes.Contains(after.Body.Bytes(), []byte(`<body data-transcription-model="speech/model&#34;&amp;&lt;">`)) {
		t.Fatal("expected the configured model to be escaped in the body attribute")
	}
	if after.Header().Get("Content-Security-Policy") != before.Header().Get("Content-Security-Policy") {
		t.Fatal("the model setting changed the content security policy")
	}
}

func TestChatPDFAssetIntegrityAndLicenses(t *testing.T) {
	cfg := &Config{Server: ServerConfig{Port: 1}, Default: &UpstreamConfig{URL: "http://unused"}}
	ps := newTestProxy(t, cfg)
	if err := ps.loadChatHTML("../chat/chat.html"); err != nil {
		t.Fatal(err)
	}
	if err := ps.loadChatAssets("../chat/assets"); err != nil {
		t.Fatal(err)
	}
	page := doReq(t, ps, http.MethodGet, "/", "", nil)
	integrity := "sha256-" + ps.chatAssetScriptHash
	if !strings.Contains(page.Body.String(), `<meta name="pdf-integrity" content="`+integrity+`">`) ||
		!strings.Contains(page.Header().Get("Content-Security-Policy"), "'"+integrity+"'") {
		t.Fatal("PDF module integrity must match the page's script policy")
	}
	for path, notice := range map[string]string{
		"/chat/vendor/LICENSE":       "Apache License",
		"/chat/vendor/cmaps/LICENSE": "Adobe Systems Incorporated",
	} {
		rec := doReq(t, ps, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") ||
			!strings.Contains(rec.Body.String(), notice) {
			t.Errorf("license %s was not served as text", path)
		}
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

func TestTopologyPreservesBackendMemory(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"node":{"memory":{"ram_used_mib":12},"host_memory":{"ram_used_mib":5000}},"memory":{"ram_used_mib":3500,"vram_used_mib":1024}}`)
	}))
	defer remote.Close()
	cfg, _, _ := baseCfg(t)
	cfg.Nodes[0].URL = remote.URL
	rec := doReq(t, newTestProxy(t, cfg), http.MethodGet, "/trunk/v1/topology", "", map[string]string{"Authorization": "Bearer tok"})
	var topo struct {
		Upstreams []struct {
			Memory map[string]int
			Node   struct {
				Host map[string]int `json:"host_memory"`
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &topo); err != nil {
		t.Fatal(err)
	}
	if len(topo.Upstreams) != 1 || topo.Upstreams[0].Memory["vram_used_mib"] != 1024 || topo.Upstreams[0].Node.Host["ram_used_mib"] != 5000 {
		t.Fatal(rec.Body.String())
	}
}
