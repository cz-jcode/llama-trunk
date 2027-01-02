package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestRewriteUIRoots(t *testing.T) {
	in := `<a href="/a.css">x</a><script>fetch('/v1/m');fetch("http://x/y");url(/b.css);href="//cdn/z";x.replace(/re/g,"")</script><use href="web/sprite.svg#i-chat"/><circle transform="rotate(135 60 60)"/>`
	out := string(rewriteUIRoots([]byte(in), "/trunk/v1/ui/up"))
	if !strings.Contains(out, `href="/trunk/v1/ui/up/a.css"`) {
		t.Error("attr not rewritten:", out)
	}
	if !strings.Contains(out, `fetch('/trunk/v1/ui/up/v1/m')`) {
		t.Error("js string not rewritten:", out)
	}
	if !strings.Contains(out, `url(/trunk/v1/ui/up/b.css)`) {
		t.Error("css url not rewritten:", out)
	}
	if strings.Contains(out, "/trunk/v1/ui/up/cdn") {
		t.Error("protocol-relative rewritten:", out)
	}
	if !strings.Contains(out, `fetch("http://x/y")`) {
		t.Error("scheme-qualified rewritten:", out)
	}
	if !strings.Contains(out, `replace(/re/g,"")`) {
		t.Error("js regex literal rewritten:", out)
	}
	if !strings.Contains(out, `<use href="web/sprite.svg#i-chat"/>`) {
		t.Error("self-closing tag mangled:", out)
	}
	if !strings.Contains(out, `transform="rotate(135 60 60)"/>`) {
		t.Error("self-closing tag mangled:", out)
	}
	if strings.Contains(out, "/trunk/v1/ui/up/>") {
		t.Error("prefix injected into self-closing tag:", out)
	}
	tick := string(rewriteUIRoots([]byte("s.replace(/`([^`\\n]+)`/g, \"\"); fetch('/v1/m')"), "/p"))
	if !strings.Contains(tick, "s.replace(/`([^`\\n]+)`/g, \"\")") {
		t.Error("backtick regex literal rewritten:", tick)
	}
	if !strings.Contains(tick, "fetch('/p/v1/m')") {
		t.Error("single-quoted string not rewritten:", tick)
	}
}

func mintUISID(t *testing.T, ps *ProxyServer) string {
	t.Helper()
	rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui-session", "", map[string]string{"Authorization": "Bearer tok"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("session status %d", rec.Code)
	}
	c := rec.Header().Get("Set-Cookie")
	if !strings.Contains(c, uiSessionCookie+"=") || !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "Path="+nodeUIPrefix) {
		t.Fatal("bad cookie:", c)
	}
	return strings.Split(strings.Split(c, "=")[1], ";")[0]
}

func TestNodeUISessionAndProxy(t *testing.T) {
	var gotPath, gotAuth, gotDepth string
	gotCookie := false
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotDepth = r.Header.Get("X-Upstream-Depth")
		gotCookie = r.Header.Get("Cookie") != ""
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Set-Cookie", "sess=1; Path=/; HttpOnly")
		// A node CSP with script hashes would not survive the URL rewrite.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'sha256-abc'")
		io.WriteString(w, `<a href="/a.css">x</a>`)
	}))
	defer node.Close()
	cfg, _, _ := baseCfg(t)
	cfg.Nodes[0].URL = node.URL
	cfg.Nodes[0].APIKey = "nk"
	ps := newTestProxy(t, cfg)

	if rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui/up/", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("proxy status %d, want 401", rec.Code)
	}
	if rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui-session", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session status %d, want 401", rec.Code)
	}
	sid := mintUISID(t, ps)

	rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui/up/", "", map[string]string{"Cookie": uiSessionCookie + "=" + sid})
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status %d", rec.Code)
	}
	if gotPath != "/" {
		t.Errorf("node path %q, want /", gotPath)
	}
	if gotAuth != "Bearer nk" {
		t.Errorf("node auth %q, want Bearer nk", gotAuth)
	}
	if gotDepth != "1" {
		t.Errorf("depth %q, want 1", gotDepth)
	}
	if gotCookie {
		t.Error("session cookie forwarded to node")
	}
	if !strings.Contains(rec.Body.String(), `href="/trunk/v1/ui/up/a.css"`) {
		t.Error("html not rewritten:", rec.Body.String())
	}
	if sc := rec.Header().Get("Set-Cookie"); !strings.Contains(sc, "Path=/trunk/v1/ui/up") {
		t.Error("cookie path not scoped:", sc)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); csp != "" {
		t.Error("node CSP passed through; its script hashes would block the rewritten page:", csp)
	}
}

func TestNodeUIPassesBrowserAuth(t *testing.T) {
	var gotAuth string
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer node.Close()
	cfg, _, _ := baseCfg(t)
	cfg.Nodes[0].URL = node.URL // no node key: the browser's own key passes
	ps := newTestProxy(t, cfg)
	sid := mintUISID(t, ps)
	rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui/up/", "", map[string]string{
		"Cookie":        uiSessionCookie + "=" + sid,
		"Authorization": "Bearer browser-key",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if gotAuth != "Bearer browser-key" {
		t.Errorf("node auth %q, want Bearer browser-key", gotAuth)
	}
}

func TestNodeUIProxyChained(t *testing.T) {
	var trunkPath, trunkDepth string
	trunkCookie := false
	trunk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/topology":
			http.NotFound(w, r)
		case "/trunk/v1/topology":
			io.WriteString(w, `{"node":{"name":"t"},"upstreams":[{"name":"deep","url":"http://unused"}]}`)
		default:
			trunkPath = r.URL.Path
			trunkDepth = r.Header.Get("X-Upstream-Depth")
			trunkCookie = r.Header.Get("Cookie") != ""
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer trunk.Close()
	cfg, _, _ := baseCfg(t)
	cfg.Nodes[0].URL = trunk.URL
	ps := newTestProxy(t, cfg)
	sid := mintUISID(t, ps)
	rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui/deep/x", "", map[string]string{"Cookie": uiSessionCookie + "=" + sid})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if trunkPath != "/trunk/v1/ui/deep/x" {
		t.Errorf("trunk path %q", trunkPath)
	}
	if trunkDepth != "1" {
		t.Errorf("depth %q, want 1", trunkDepth)
	}
	if trunkCookie {
		t.Error("session cookie forwarded along the chain")
	}
}

func TestNodeUIMethodsAndErrors(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	sid := mintUISID(t, ps)
	cookie := map[string]string{"Cookie": uiSessionCookie + "=" + sid}
	if rec := doReq(t, ps, http.MethodDelete, "/trunk/v1/ui/up/", "", cookie); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("delete status %d, want 405", rec.Code)
	}
	if rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui/nope/", "", cookie); rec.Code != http.StatusNotFound {
		t.Errorf("unknown node status %d, want 404", rec.Code)
	}
	if rec := doReq(t, ps, http.MethodGet, "/trunk/v1/ui/up/", "", map[string]string{"Cookie": cookie["Cookie"], "X-Upstream-Depth": "6"}); rec.Code != http.StatusForbidden {
		t.Errorf("deep status %d, want 403", rec.Code)
	}
}

func TestNodeLogsBridgeAndFlags(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/topology":
			http.NotFound(w, r)
		case "/trunk/v1/topology":
			io.WriteString(w, `{"node":{"name":"r"},"logs":true,"upstreams":[]}`)
		case "/trunk/v1/logs":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: \"remote line\"\n\n")
		}
	}))
	defer remote.Close()
	cfg, _, _ := baseCfg(t)
	cfg.Nodes[0].URL = remote.URL
	ps := newTestProxy(t, cfg)
	rec := doReq(t, ps, http.MethodGet, "/trunk/v1/topology", "", map[string]string{"Authorization": "Bearer tok"})
	var topo struct {
		Upstreams []struct {
			Logs bool `json:"logs"`
		} `json:"upstreams"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &topo); err != nil {
		t.Fatal(err)
	}
	if len(topo.Upstreams) != 1 || !topo.Upstreams[0].Logs {
		t.Fatalf("upstream logs flag missing: %s", rec.Body.String())
	}
	rec = doReq(t, ps, http.MethodGet, "/trunk/v1/logs/up", "", map[string]string{"Authorization": "Bearer tok"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "remote line") {
		t.Fatalf("bridge status %d: %s", rec.Code, rec.Body.String())
	}
	if rec = doReq(t, ps, http.MethodGet, "/trunk/v1/logs/nope", "", map[string]string{"Authorization": "Bearer tok"}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown node logs status %d, want 404", rec.Code)
	}
}

func TestNodeLogsExecStream(t *testing.T) {
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}
	cfg, _, _ := baseCfg(t)
	cfg.Nodes[0].Exec = ExecSpec{Args: []string{"/bin/sh", "-c", "echo hello-node-logs; sleep 30"}}
	ps := newTestProxy(t, cfg)
	ps.sup = NewSupervisor(NewLogger())
	ps.sup.Start(cfg)
	t.Cleanup(ps.sup.Stop)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.handle(w, r)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/trunk/v1/logs/up", nil)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d type %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	found := false
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), "hello-node-logs") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("exec line never streamed")
	}
}

func TestHomeUIFromTopology(t *testing.T) {
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.Header.Get("Authorization") != "Bearer lk" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<script src="/app.js"></script>`)
	}))
	defer home.Close()
	for _, node := range []string{"up", "default"} {
		cfg, _, _ := baseCfg(t)
		cfg.Default.Name = "switch"
		cfg.Default.URL = home.URL
		cfg.Nodes[0].Name = node
		ps := newTestProxy(t, cfg)
		rec := doReq(t, ps, http.MethodGet, "/trunk/v1/topology", "", map[string]string{"Authorization": "Bearer tok"})
		var topo struct{ HomeUIName string }
		if err := json.Unmarshal(rec.Body.Bytes(), &topo); err != nil {
			t.Fatal(err)
		}
		if topo.HomeUIName == "" || topo.HomeUIName == node {
			t.Fatalf("invalid home UI name %q for node %q", topo.HomeUIName, node)
		}
		path := nodeUIPrefix + topo.HomeUIName + "/"
		rec = doReq(t, ps, http.MethodGet, path, "", map[string]string{"Cookie": uiSessionCookie + "=" + mintUISID(t, ps)})
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), path+"app.js") {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}
