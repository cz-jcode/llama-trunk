package main

import (
	"bytes"
	"encoding/pem"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoveryPacket(t *testing.T) {
	ip := net.ParseIP("192.168.1.3")
	packet := []byte(`{"protocol":"llama-trunk/1","name":"gpu-a","port":443,"url":"http://other"}`)
	n, ok := discoveredNode(packet, ip)
	if !ok || n.URL != "https://192.168.1.3:443" || n.Name != "gpu-a" {
		t.Fatal(n)
	}
	for _, bad := range []string{"a/b", "a b", "a_b", "$HOME", ""} {
		if _, ok := discoveredNode(bytes.ReplaceAll(packet, []byte("gpu-a"), []byte(bad)), ip); ok {
			t.Fatal(bad)
		}
	}
}

func TestPairTLS(t *testing.T) {
	cfg := &Config{Server: ServerConfig{APIKey: "test-key"}}
	ps := NewProxyServer(cfg, NewLogger(), "test")
	srv := httptest.NewTLSServer(ps.srv.Handler)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	n := UpstreamConfig{Name: "test", URL: srv.URL, CAFile: path}
	if err := verifyPair(n, "test-key"); err != nil {
		t.Fatal(err)
	}
	if verifyPair(n, "wrong") == nil {
		t.Fatal("accepted wrong key")
	}
	cfg.Server.APIKey = ""
	if verifyPair(n, "test-key") == nil {
		t.Fatal("accepted anonymous server")
	}
}

func TestPairConfig(t *testing.T) {
	t.Setenv("TOPOLOGY", "lab")
	t.Setenv("LOCAL", "never-write-this")
	data := []byte(`server:
  port: 18080
  api_key: $LOCAL # keep this
topologies:
  main: {nodes: []}
  lab:
    default:
      url: http://localhost:1234
      exec: [test, arg]
`)
	n := UpstreamConfig{Name: "a", URL: "https://192.168.1.1:443", APIKey: "$LLAMA_TRUNK_A_TOKEN"}
	out, err := appendNode(data, "lab", n)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := parseConfig("test", out)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Topologies["main"].Nodes) != 0 || len(cfg.Nodes) != 1 || !alreadyConfigured(cfg, n) || len(cfg.Default.Exec.Args) != 2 || !bytes.Contains(out, []byte("$LOCAL # keep this")) || !bytes.Contains(out, []byte(n.APIKey)) || bytes.Contains(out, []byte("never-write-this")) {
		t.Fatal(string(out))
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if replaceConfig(path, nil, out) == nil {
		t.Fatal("overwrote concurrent change")
	}
	if err := replaceConfig(path, data, out); err != nil {
		t.Fatal(err)
	}
}

func TestPairSkipsPipedInputBeforeConfig(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	original := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = original }()
	err = pairNodes(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil || !strings.Contains(err.Error(), "pairing skipped") {
		t.Fatalf("expected early refusal before config lookup, got %v", err)
	}
}
