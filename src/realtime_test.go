package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestRealtimeChain(t *testing.T) {
	backend := httptest.NewTLSServer(websocket.Server{Handler: func(ws *websocket.Conn) {
		r := ws.Request()
		protocol := r.Header.Get("Sec-WebSocket-Protocol")
		if r.URL.RawQuery != "model=voice" || r.URL.Path != realtimePath ||
			r.Header.Get("Authorization") != "Bearer backend" || r.Header.Get("X-Upstream-Depth") != "2" ||
			r.Header.Get("Origin") != "" || r.Header.Get("Cookie") != "" || (protocol != "" && protocol != "realtime") {
			t.Errorf("wrong handshake: %s %v", r.URL, r.Header)
		}
		var data string
		if err := websocket.Message.Receive(ws, &data); err != nil {
			t.Error(err)
			return
		}
		if err := websocket.Message.Send(ws, "echo "+data); err != nil {
			t.Error(err)
		}
	}})
	defer backend.Close()
	child := newTestProxy(t, &Config{Server: ServerConfig{Port: 1, APIKey: "hop"}, Default: &UpstreamConfig{URL: backend.URL, APIKey: "backend", Insecure: true}})
	middle := httptest.NewServer(http.HandlerFunc(child.handle))
	defer middle.Close()
	cfg := &Config{Server: ServerConfig{Port: 1, APIKey: "tok", CORSAllowOrigins: []string{"https://chat.test"}}, Nodes: []UpstreamConfig{{Name: "child", URL: middle.URL, APIKey: "hop"}}}
	front := httptest.NewServer(http.HandlerFunc(newTestProxy(t, cfg).handle))
	defer front.Close()
	for _, browser := range []bool{false, true} {
		c, err := websocket.NewConfig("ws"+strings.TrimPrefix(front.URL, "http")+realtimePath+"?model=child%2Fvoice", "https://chat.test")
		if err != nil {
			t.Fatal(err)
		}
		c.Header.Set("Cookie", "private=value")
		if browser {
			c.Protocol = []string{"realtime", "trunk-key.dG9r"}
		} else {
			c.Header.Set("Authorization", "Bearer tok")
		}
		conn, err := c.DialContext(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if err := websocket.Message.Send(conn, "hello"); err != nil {
			t.Fatal(err)
		}
		var message string
		if err := websocket.Message.Receive(conn, &message); err != nil || message != "echo hello" {
			t.Fatalf("reply %q: %v", message, err)
		}
		conn.Close()
	}
}

func TestRealtimeGuards(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	for _, tc := range []struct {
		query, extra, value string
		status              int
	}{
		{"model=x", "Authorization", "Bearer wrong", 401},
		{"model=x", "Origin", "https://untrusted.test", 403},
		{"model=x", "Upgrade", "", 426},
		{"model=x", "X-Upstream-Depth", "6", 508},
		{"model=x", "Sec-WebSocket-Key", "abc", 400},
		{"model=x&model=y", "", "", 400},
		{"model=up/", "", "", 400},
		{"model=other/x", "", "", 400},
		{"", "", "", 400},
	} {
		h := map[string]string{"Authorization": "Bearer tok", "Connection": "Upgrade", "Upgrade": "websocket", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==", "Sec-WebSocket-Version": "13"}
		if tc.extra != "" {
			h[tc.extra] = tc.value
		}
		if rec := doReq(t, ps, "GET", realtimePath+"?"+tc.query, "", h); rec.Code != tc.status {
			t.Errorf("%+v: %d %s", tc, rec.Code, rec.Body.String())
		}
	}
	cfg.Server.ForwardPaths = []string{"/v1/chat/completions"}
	if rec := doReq(t, ps, "GET", realtimePath, "", map[string]string{"Authorization": "Bearer tok"}); rec.Code != 403 {
		t.Fatalf("allowlist: %d", rec.Code)
	}
}

func TestVoiceWorklet(t *testing.T) {
	cfg, _, _ := baseCfg(t)
	ps := newTestProxy(t, cfg)
	if err := ps.loadChatHTML("../chat/chat.html"); err != nil {
		t.Fatal(err)
	}
	if err := ps.loadChatAssets("../chat/assets"); err != nil {
		t.Fatal(err)
	}
	rec := doReq(t, ps, "GET", "/chat/voice.js", "", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") || !strings.Contains(rec.Body.String(), "voice-capture") {
		t.Fatal("missing voice worklet")
	}
	if !strings.Contains(ps.chatScriptSrc("localhost:18080"), "localhost:18080/chat/voice.js") || strings.Contains(ps.chatScriptSrc("example.org; unsafe-inline"), "unsafe-inline") {
		t.Fatal("unexpected worklet policy")
	}
}
