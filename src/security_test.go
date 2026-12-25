package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsAllowedOrigin(t *testing.T) {
	c := &Config{Server: ServerConfig{CORSAllowOrigins: []string{"https://app.example", "localhost"}}}
	cases := []struct {
		origin string
		want   bool
	}{
		{"", false},
		{"https://app.example", true},
		{"HTTPS://APP.EXAMPLE", true}, // matched case-insensitively
		{"https://evil.example", false},
		{"http://localhost:3000", true},
		{"http://127.0.0.1:3000", true},
		{"http://evil.example", false},
	}
	for _, tc := range cases {
		if got := c.isAllowedOrigin(tc.origin); got != tc.want {
			t.Errorf("isAllowedOrigin(%q) = %v, want %v", tc.origin, got, tc.want)
		}
	}
	any := &Config{Server: ServerConfig{CORSAllowOrigins: []string{"*"}}}
	if !any.isAllowedOrigin("https://x") {
		t.Error("* should allow any origin")
	}
	none := &Config{Server: ServerConfig{CORSAllowOrigins: []string{"none"}}}
	if none.isAllowedOrigin("https://x") {
		t.Error("none should allow nothing")
	}
}

func TestAllowsAnyOrigin(t *testing.T) {
	any := &Config{Server: ServerConfig{CORSAllowOrigins: []string{"*"}}}
	if !any.allowsAnyOrigin() {
		t.Error("* should allow any origin")
	}
	local := &Config{Server: ServerConfig{CORSAllowOrigins: []string{"localhost"}}}
	if local.allowsAnyOrigin() {
		t.Error("localhost should not allow any origin")
	}
}

func TestTokenMatches(t *testing.T) {
	req := func(headers map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		return r
	}
	if !tokenMatches(req(map[string]string{"Authorization": "Bearer secret"}), "secret") {
		t.Error("Bearer token should match")
	}
	if !tokenMatches(req(map[string]string{"Authorization": "secret"}), "secret") {
		t.Error("bare token should match")
	}
	if !tokenMatches(req(map[string]string{"X-Api-Key": "secret"}), "secret") {
		t.Error("X-Api-Key should match")
	}
	if tokenMatches(req(map[string]string{"Authorization": "Bearer wrong"}), "secret") {
		t.Error("wrong token should not match")
	}
	if tokenMatches(req(nil), "secret") {
		t.Error("missing token should not match")
	}
	if tokenMatches(req(map[string]string{"Authorization": "Bearer "}), "secret") {
		t.Error("empty bearer should not match")
	}
}
