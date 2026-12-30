package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientKeys(t *testing.T) {
	const data = `
server:
  port: 18080
  discovery_name: gpu
  tls_cert: cert.pem
  tls_key: key.pem
  api_key:
    - $OFFICE_TOKEN
    - description: "Laptop"
      key: ${LAPTOP_TOKEN}
topologies:
  main: {default: {url: "http://localhost:8080"}}
`
	t.Setenv("OFFICE_TOKEN", "office-secret")
	t.Setenv("LAPTOP_TOKEN", "laptop-secret")
	cfg, err := parseConfig("test", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Server.pageReaderEnabled() {
		t.Fatal("expected page reader")
	}
	ps := NewProxyServer(cfg, NewLogger(), "test")
	check := func(header, value string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/trunk/v1/health", nil)
		r.Header.Set(header, value)
		w := httptest.NewRecorder()
		ps.srv.Handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("expected %d, got %d", want, w.Code)
		}
	}
	check("Authorization", "Bearer office-secret", 200)
	check("X-Api-Key", "laptop-secret", 200)
	check("Authorization", "", 401)
	check("Authorization", "Bearer wrong", 401)
	cfg.Server.APIKeys = cfg.Server.APIKeys[:1]
	check("X-Api-Key", "laptop-secret", 401)
	for _, value := range []string{"", "office-secret"} {
		t.Setenv("LAPTOP_TOKEN", value)
		if _, err := parseConfig("test", []byte(data)); err == nil || strings.Contains(err.Error(), "office-secret") {
			t.Fatal("expected safe config error")
		}
	}
}

func TestServerAPIKeyForms(t *testing.T) {
	t.Setenv("FIRST", "alpha")
	t.Setenv("SECOND", "beta")
	parse := func(value string) (*Config, error) {
		return parseConfig("test", []byte("server:\n  port: 18080\n  "+value+"\ntopologies:\n  main: {default: {url: 'http://localhost:8080'}}\n"))
	}
	for _, value := range []string{"api_key: [$FIRST, $SECOND]", "api_key:\n    - $FIRST\n    - $SECOND", "api_key: [$FIRST, {description: Office, key: $SECOND}]"} {
		cfg, err := parse(value)
		if err != nil {
			t.Fatal(err)
		}
		if len(cfg.Server.APIKeys) != 2 || cfg.Server.APIKeys[0].Key != "alpha" || cfg.Server.APIKeys[1].Key != "beta" {
			t.Fatal("incorrect list expansion")
		}
	}
	for _, value := range []string{"[]", "[null]", "[{}]", "[alpha, alpha]", "[alpha, '']", "{key: alpha}", "[[alpha]]"} {
		if _, err := parse("api_key: " + value); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
}

func TestUpstreamRejectsMultipleKeys(t *testing.T) {
	for _, backend := range []string{"default: {url: 'http://home', api_key: [a,b]}", "nodes: [{name: remote, url: 'https://remote', api_key: [a,b]}]"} {
		if _, err := parseConfig("test", []byte("server: {port: 18080}\ntopologies:\n  main:\n    "+backend)); err == nil {
			t.Fatal("accepted multiple upstream tokens")
		}
	}
}
