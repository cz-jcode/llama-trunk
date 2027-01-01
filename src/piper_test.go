package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSpeechRouting(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.Header.Get("Authorization") != "Bearer node" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/synthesize", "/":
			if body["text"] != "Hello" || body["voice"] != "alice" || len(body) != 2 || r.URL.RawQuery != "" {
				t.Errorf("Piper received %v %v", r.URL, body)
			}
		case "/v1/audio/speech":
			if body["model"] != "default" || body["input"] != "Hello" {
				t.Errorf("OpenAI received %v", body)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Write([]byte("RIFF\x00\x01"))
	}))
	defer backend.Close()
	for _, path := range []string{"/synthesize", "/", ""} {
		cfg := &Config{Server: ServerConfig{Port: 1, APIKey: "client"}, Nodes: []UpstreamConfig{{Name: "speaker", URL: backend.URL, APIKey: "node", PiperPath: path}}}
		ps := newTestProxy(t, cfg)
		h := map[string]string{"Authorization": "Bearer client", "Content-Type": "application/json"}
		rec := doReq(t, ps, "POST", "/v1/audio/speech?ignore=true", `{"model":"speaker/default","voice":"alice","input":"Hello","response_format":"wav","extra":true}`, h)
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "audio/wav" || rec.Body.String() != "RIFF\x00\x01" {
			t.Fatalf("path %q: %d %q", path, rec.Code, rec.Body.String())
		}
		if path != "" {
			for _, bad := range []string{`{"model":"speaker/default"}`, `{"model":"speaker/default","input":"Hello","response_format":"mp3"}`, `{"model":"speaker/wrong","input":"Hello"}`} {
				if doReq(t, ps, "POST", "/v1/audio/speech", bad, h).Code != 400 {
					t.Errorf("accepted %s", bad)
				}
			}
		}
	}
}

func TestSpeechConfig(t *testing.T) {
	data := `server:
  port: 18080
ui:
  transcription_model: speech/whisper
  speech_model: piper/default
  speech_voice: 'test"<'
topologies:
  main:
    nodes:
      - name: piper
        url: http://localhost:5000
        piper_path: /synthesize
`
	t.Setenv("TOPOLOGY", "main")
	cfg, err := parseConfig("test", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	ps := newTestProxy(t, cfg)
	if err := ps.loadChatHTML("../chat/chat.html"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ps.chatHTML), `content="piper/default" data-voice="test&#34;&lt;" data-silence-ms="1200"`) {
		t.Fatal("missing or unescaped voice")
	}
	cfg.UI.SpeechSilenceMS = new(int)
	if err := ps.loadChatHTML("../chat/chat.html"); err != nil || !strings.Contains(string(ps.chatHTML), `data-silence-ms="0"`) {
		t.Fatalf("manual mode: %v", err)
	}
	*cfg.UI.SpeechSilenceMS = -1
	if cfg.Validate() == nil {
		t.Fatal("accepted negative silence interval")
	}
	cfg.UI.SpeechSilenceMS = nil
	cfg.Nodes[0].PiperPath = "/admin"
	if cfg.Validate() == nil {
		t.Fatal("accepted invalid Piper endpoint")
	}
}
