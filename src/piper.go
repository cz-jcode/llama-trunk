package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// Piper serves the voice selected at startup. The default route deliberately
// leaves voice selection to that server. Only synthesis fields cross the hop.
func (ps *ProxyServer) forwardPiper(w http.ResponseWriter, r *http.Request, up *UpstreamConfig, body []byte, model string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSONError(w, http.StatusMethodNotAllowed, "speech requires POST")
		return
	}
	var req struct {
		Input  string `json:"input"`
		Voice  string `json:"voice"`
		Format string `json:"response_format"`
	}
	if model != "default" || json.Unmarshal(body, &req) != nil || strings.TrimSpace(req.Input) == "" {
		writeJSONError(w, http.StatusBadRequest, "Piper requires model default and a non-empty input")
		return
	}
	if req.Format != "" && req.Format != "wav" {
		writeJSONError(w, http.StatusBadRequest, "Piper supports WAV output only")
		return
	}
	payload := map[string]string{"text": req.Input}
	if req.Voice != "" && req.Voice != "default" {
		payload["voice"] = req.Voice
	}
	data, _ := json.Marshal(payload)
	out := r.Clone(r.Context())
	out.URL.Path = up.PiperPath
	out.URL.RawPath = ""
	out.URL.RawQuery = ""
	out.Header = http.Header{"Content-Type": {"application/json"}, "Accept": {"audio/wav"}}
	ps.ups.Forward(w, out, up, data, "")
}
