package main

import (
	"encoding/json"
	"testing"
)

// FuzzScanRequest checks the two invariants scanRequest must hold (see the
// note at the top of jsonscan.go): it never accepts a body encoding/json
// rejects, and it never reads "model" differently.
func FuzzScanRequest(f *testing.F) {
	f.Add([]byte(`{"model":"m","stream":true}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"MODEL":"x","stream":false}`))
	f.Add([]byte(`{"model":null}`))
	f.Add([]byte(`{"model":"a","model":"b"}`))
	f.Add([]byte(`{"return_progress":true}`))
	f.Add([]byte(`{"model":"x","nested":{"a":[1,2,3]}}`))
	f.Add([]byte(``))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"model":123}`))

	f.Fuzz(func(t *testing.T, body []byte) {
		got, ok := scanRequest(body)
		if !ok {
			return // declining is always safe: the caller falls back to encoding/json
		}
		// Accepted → the body must be syntactically valid JSON.
		var probe any
		if err := json.Unmarshal(body, &probe); err != nil {
			t.Fatalf("scanRequest accepted invalid JSON %q: %v", body, err)
		}
		// "model" must match encoding/json's case-insensitive field matching.
		var req struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("scanRequest accepted %q but model decode failed: %v", body, err)
		}
		if got.model != req.Model {
			t.Fatalf("model mismatch: scan=%q json=%q body=%q", got.model, req.Model, body)
		}
	})
}
