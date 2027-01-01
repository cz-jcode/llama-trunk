package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigDefaultsAndProfileResolution(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	os.WriteFile(path, []byte(`
server:
  port: 18080
  api_key: $TRUNK_TOKEN
ui:
  enabled: false
topologies:
  only:
    default:
      url: http://127.0.0.1:8080
    nodes:
      - {name: up, url: "http://up"}
`), 0o600)
	t.Setenv("TRUNK_TOKEN", "secret")
	os.Unsetenv("TOPOLOGY")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Host != "0.0.0.0" {
		t.Errorf("host default = %q", cfg.Server.Host)
	}
	if cfg.Server.CORSPreflightMaxAge != defaultCORSPreflightMaxAge {
		t.Errorf("cors max age default = %d", cfg.Server.CORSPreflightMaxAge)
	}
	if cfg.Server.APIKey != "secret" {
		t.Errorf("api_key not expanded: %q", cfg.Server.APIKey)
	}
	if cfg.UI.enabled() {
		t.Error("ui should be disabled")
	}
	if cfg.ExportLogs {
		t.Error("logs should be disabled by default")
	}
	// Single topology → used even though $TOPOLOGY is unset (defaults to main).
	if cfg.Topology != "only" {
		t.Errorf("topology = %q, want only", cfg.Topology)
	}
	if cfg.Default == nil || cfg.Default.URL != "http://127.0.0.1:8080" {
		t.Errorf("default = %+v", cfg.Default)
	}
	if len(cfg.Nodes) != 1 || cfg.Nodes[0].Name != "up" {
		t.Errorf("nodes = %+v", cfg.Nodes)
	}
}

func TestConfigProfileSelection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	os.WriteFile(path, []byte(`
server: {port: 1}
topologies:
  master: {nodes: [{name: a, url: "http://a"}]}
  rtx: {export_logs: true, nodes: [{name: b, url: "http://b"}]}
`), 0o600)
	t.Setenv("TOPOLOGY", "rtx")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Topology != "rtx" || cfg.Nodes[0].Name != "b" {
		t.Errorf("topology = %q nodes = %+v", cfg.Topology, cfg.Nodes)
	}
	if !cfg.ExportLogs {
		t.Error("logs should be enabled in the selected topology")
	}
	t.Setenv("TOPOLOGY", "master")
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ExportLogs {
		t.Error("enabling logs in rtx should not enable them in master")
	}
	t.Setenv("TOPOLOGY", "nope")
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("unknown topology accepted")
	}
}

func TestConfigTLSMustPair(t *testing.T) {
	cfg := &Config{Server: ServerConfig{Port: 1, TLSCert: "a.pem"}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("tls_cert without tls_key accepted")
	}
}

func TestConfigNodeValidation(t *testing.T) {
	base := func(nodes ...UpstreamConfig) *Config {
		return &Config{Server: ServerConfig{Port: 1}, Topology: "p", Nodes: nodes}
	}
	if err := base(UpstreamConfig{Name: "up", URL: "http://x"}).Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := base(UpstreamConfig{Name: "up", URL: "ftp://x"})
	if err := bad.Validate(); err == nil {
		t.Fatal("bad scheme accepted")
	}
	dup := base(UpstreamConfig{Name: "up", URL: "http://x"}, UpstreamConfig{Name: "up", URL: "http://y"})
	if err := dup.Validate(); err == nil {
		t.Fatal("duplicate node name accepted")
	}
	slash := base(UpstreamConfig{Name: "a/b", URL: "http://x"})
	if err := slash.Validate(); err == nil {
		t.Fatal("slash in node name accepted")
	}
	none := &Config{Server: ServerConfig{Port: 1}}
	if err := none.Validate(); err == nil {
		t.Fatal("empty nodes accepted")
	}
}

func TestConfigCAFileValidation(t *testing.T) {
	dir := t.TempDir()
	caPEM, _ := newTestCA(t)
	caPath := filepath.Join(dir, "ca.pem")
	os.WriteFile(caPath, caPEM, 0o600)
	ok := &Config{Server: ServerConfig{Port: 1}, Topology: "p", Nodes: []UpstreamConfig{{Name: "up", URL: "https://x", CAFile: caPath}}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid ca_file rejected: %v", err)
	}
	missing := &Config{Server: ServerConfig{Port: 1}, Topology: "p", Nodes: []UpstreamConfig{{Name: "up", URL: "https://x", CAFile: filepath.Join(dir, "nope.pem")}}}
	if err := missing.Validate(); err == nil {
		t.Fatal("missing ca_file accepted")
	}
	garbage := filepath.Join(dir, "g.pem")
	os.WriteFile(garbage, []byte("nope"), 0o600)
	bad := &Config{Server: ServerConfig{Port: 1}, Topology: "p", Nodes: []UpstreamConfig{{Name: "up", URL: "https://x", CAFile: garbage}}}
	if err := bad.Validate(); err == nil {
		t.Fatal("garbage ca_file accepted")
	}
}

func TestExpandSecret(t *testing.T) {
	t.Setenv("FOO", "bar")
	if got := expandSecret("$FOO"); got != "bar" {
		t.Errorf("expandSecret($FOO) = %q", got)
	}
	if got := expandSecret("plain"); got != "plain" {
		t.Errorf("expandSecret(plain) = %q", got)
	}
}

func TestDisabledBackends(t *testing.T) {
	t.Setenv("TOPOLOGY", "main")
	cfg, err := parseConfig("test", []byte(`
server: {port: 18080}
ui:
  speech_model: off-node/default
  speech_options:
    - {model: active/default, voice: 'Jirka"<'}
topologies:
  main:
    default: {enabled: false, exec: run-home}
    nodes:
      - {name: off-node, enabled: false, url: invalid, exec: run-off}
      - {name: active, enabled: false, ca_file: missing.pem, exec: {invalid: true}}
      - {name: active, enabled: true, url: 'http://localhost:5000', exec: run-active}
      - {name: implicit, url: 'http://localhost:5001', exec: run-implicit}
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default != nil || len(cfg.Nodes) != 2 || cfg.Nodes[0].Name != "active" || cfg.Nodes[1].Name != "implicit" {
		t.Fatalf("unexpected active nodes: %+v", cfg.Nodes)
	}
	if targets := execTargets(cfg); len(targets) != 2 || targets[0].label != "active" || targets[1].label != "implicit" {
		t.Fatalf("unexpected exec targets: %+v", targets)
	}
	ps := newTestProxy(t, cfg)
	if _, _, ok := ps.resolveNode("off-node/default"); ok {
		t.Fatal("disabled node still routable")
	}
	if err := ps.loadChatHTML("../chat/chat.html"); err != nil {
		t.Fatal(err)
	}
	page := string(ps.chatHTML)
	if strings.Contains(page, "off-node/default") || !strings.Contains(page, `content="active/default" data-voice="Jirka&#34;&lt;"`) {
		t.Fatal("unexpected speech choices")
	}
}
