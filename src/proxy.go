package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type chatAsset struct {
	contentType string
	data        []byte
}

// ProxyServer is the HTTP server clients connect to. It is a thin front:
// public surface (TLS, token, CORS, chat UI) plus routing to the local
// backend and chained upstreams. It holds no model lifecycle.
type ProxyServer struct {
	cfg                 *Config
	srv                 *http.Server
	logger              *CondLogger
	ups                 *UpstreamManager
	sup                 *Supervisor
	client              *http.Client
	chatHTML            []byte
	chatScriptHash      string
	chatAssets          map[string]chatAsset
	chatAssetScriptHash string
	pageReader          *pageReader
	version             string
	// uiSessions backs the opaque node-UI tab sessions (nodeui.go).
	uiMu       sync.Mutex
	uiSessions map[string]time.Time
}

func NewProxyServer(cfg *Config, logger *CondLogger, version string) *ProxyServer {
	ps := &ProxyServer{
		cfg:        cfg,
		logger:     logger,
		ups:        NewUpstreamManager(cfg),
		version:    version,
		client:     &http.Client{Timeout: 0, Transport: backendTransport()},
		uiSessions: map[string]time.Time{},
	}
	if cfg.Server.pageReaderEnabled() {
		ps.pageReader = newPageReader()
	}
	ps.srv = &http.Server{
		Handler:           http.HandlerFunc(ps.handle),
		ReadHeaderTimeout: 30 * time.Second,
		// WriteTimeout/ReadTimeout stay 0 for long-lived streaming.
	}
	return ps
}

func (ps *ProxyServer) ListenAndServe() error {
	addr := net.JoinHostPort(ps.cfg.Server.Host, strconv.Itoa(ps.cfg.Server.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	if ps.cfg.Server.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(ps.cfg.Server.TLSCert, ps.cfg.Server.TLSKey)
		if err != nil {
			return err
		}
		ps.srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
		ps.printHTTPSLinks(ln.Addr().(*net.TCPAddr), cert.Leaf)
		if ps.cfg.Server.DiscoveryName != "" {
			stop := make(chan struct{})
			defer close(stop)
			go advertise(ln.Addr().(*net.TCPAddr), ps.cfg.Server.DiscoveryName, stop, ps.logger)
		}
		return ps.srv.ServeTLS(ln, "", "")
	}
	ps.logger.Printf("llama-trunk %s listening on http://%s", ps.version, addr)
	return ps.srv.Serve(ln)
}

func (ps *ProxyServer) printHTTPSLinks(listener *net.TCPAddr, cert *x509.Certificate) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return
	}
	bindIP := net.ParseIP(ps.cfg.Server.Host)
	seen := map[string]bool{}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			if err != nil || !ip.IsGlobalUnicast() || seen[ip.String()] {
				continue
			}
			if !listener.IP.IsUnspecified() && !listener.IP.Equal(ip) {
				continue
			}
			if bindIP != nil && (bindIP.To4() != nil) != (ip.To4() != nil) {
				continue
			}
			seen[ip.String()] = true
			base := "https://" + net.JoinHostPort(ip.String(), strconv.Itoa(listener.Port))
			note := ""
			if cert != nil && cert.VerifyHostname(ip.String()) != nil {
				note = " (certificate does not cover this IP)"
			}
			ps.logger.Printf("  HTTPS %s: %s/v1%s", iface.Name, base, note)
			if len(ps.chatHTML) != 0 {
				ps.logger.Printf("  Local chat %s: %s/%s", iface.Name, base, note)
			}
		}
	}
}

// ── Chat UI ──────────────────────────────────

func (ps *ProxyServer) loadChatHTML(path string) error {
	page, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	_, rest, found := bytes.Cut(page, []byte("<script>"))
	script, _, closed := bytes.Cut(rest, []byte("</script>"))
	if !found || !closed || bytes.Count(page, []byte("<script>")) != 1 {
		return errors.New("expected a single inline chat script")
	}
	hash := sha256.Sum256(script)
	if model := strings.TrimSpace(ps.cfg.UI.TranscriptionModel); model != "" {
		page = bytes.Replace(page, []byte(`<body data-transcription-model="">`),
			[]byte(`<body data-transcription-model="`+html.EscapeString(model)+`">`), 1)
	}
	if model := strings.TrimSpace(ps.cfg.UI.SpeechModel); model != "" {
		pause := 1200
		if ms := ps.cfg.UI.SpeechSilenceMS; ms != nil {
			pause = *ms
		}
		var tags strings.Builder
		choices := []SpeechOption{{
			Model: model, Voice: ps.cfg.UI.SpeechVoice, Description: ps.cfg.UI.SpeechDescription,
		}}
		choices = append(choices, ps.cfg.UI.SpeechOptions...)
		for _, choice := range choices {
			if _, _, ok := ps.resolveNode(choice.Model); !ok {
				continue
			}
			fmt.Fprintf(&tags, `<meta name="speech-model" content="%s" data-voice="%s" data-silence-ms="%d" data-description="%s">`,
				html.EscapeString(choice.Model), html.EscapeString(strings.TrimSpace(choice.Voice)), pause,
				html.EscapeString(strings.TrimSpace(choice.Description)))
		}
		if tags.Len() > 0 {
			page = bytes.Replace(page, []byte(`<meta name="speech-model" content="">`), []byte(tags.String()), 1)
		}
	}
	if ps.pageReader != nil {
		page = bytes.Replace(page, []byte(`<meta name="trunk-page-reader" content="off">`),
			[]byte(`<meta name="trunk-page-reader" content="on">`), 1)
	}
	ps.chatHTML = page
	ps.chatScriptHash = base64.StdEncoding.EncodeToString(hash[:])
	return nil
}

func (ps *ProxyServer) loadChatAssets(dir string) error {
	vendor := filepath.Join(dir, "vendor")
	assets := map[string]chatAsset{}
	err := filepath.WalkDir(vendor, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(vendor, path)
		if err != nil {
			return err
		}
		if rel == "README.md" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() > 10<<20 {
			return fmt.Errorf("chat asset %s is too large", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		contentType := "application/octet-stream"
		switch filepath.Ext(rel) {
		case ".mjs", ".js":
			contentType = "text/javascript; charset=utf-8"
		case ".md", ".txt":
			contentType = "text/plain; charset=utf-8"
		}
		if entry.Name() == "LICENSE" || entry.Name() == "NOTICE" {
			contentType = "text/plain; charset=utf-8"
		}
		assets["/chat/vendor/"+filepath.ToSlash(rel)] = chatAsset{contentType: contentType, data: data}
		if rel == "pdf.min.mjs" {
			hash := sha256.Sum256(data)
			ps.chatAssetScriptHash = base64.StdEncoding.EncodeToString(hash[:])
		}
		return nil
	})
	if err != nil {
		return err
	}
	if ps.chatAssetScriptHash == "" {
		return errors.New("chat assets are missing vendor/pdf.min.mjs")
	}
	ps.chatHTML = bytes.Replace(ps.chatHTML, []byte(`<meta name="pdf-integrity" content="">`),
		[]byte(`<meta name="pdf-integrity" content="sha256-`+ps.chatAssetScriptHash+`">`), 1)
	if voice, err := os.ReadFile(filepath.Join(dir, "voice.js")); err == nil {
		assets["/chat/voice.js"] = chatAsset{contentType: "text/javascript; charset=utf-8", data: voice}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ps.chatAssets = assets
	return nil
}

// Worklet modules have no integrity option. Allow only the static module
// at the request host and reject any CSP syntax in the Host header.
var chatAssetHost = regexp.MustCompile(`^([a-zA-Z0-9.-]+|\[[0-9a-fA-F:]+\])(:[0-9]+)?$`)

func (ps *ProxyServer) chatScriptSrc(host string) string {
	src := "'sha256-" + ps.chatScriptHash + "'"
	if ps.chatAssetScriptHash != "" {
		src += " 'sha256-" + ps.chatAssetScriptHash + "'"
	}
	if _, ok := ps.chatAssets["/chat/voice.js"]; ok && chatAssetHost.MatchString(host) {
		src += " " + host + "/chat/voice.js"
	}
	return src
}

func (ps *ProxyServer) uiEnabled() bool {
	return ps.cfg.UI.enabled() && len(ps.chatHTML) != 0
}

// ── Request handling ─────────────────────────

func (ps *ProxyServer) handle(w http.ResponseWriter, r *http.Request) {
	// Chat UI (toggleable).
	if ps.uiEnabled() {
		if len(ps.chatAssets) != 0 && strings.HasPrefix(r.URL.Path, "/chat/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			asset, ok := ps.chatAssets[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", asset.contentType)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Length", strconv.Itoa(len(asset.data)))
			if r.Method == http.MethodGet {
				_, _ = w.Write(asset.data)
			}
			return
		}
		if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src "+ps.chatScriptSrc(r.Host)+"; style-src 'unsafe-inline'; connect-src 'self' https://api.duckduckgo.com https://api.gdeltproject.org https://hn.algolia.com https://en.wikipedia.org; img-src data: blob:; worker-src 'self'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
			w.Header().Set("Content-Length", strconv.Itoa(len(ps.chatHTML)))
			if r.Method == http.MethodGet {
				_, _ = w.Write(ps.chatHTML)
			}
			return
		}
	}
	if r.URL.Path == "/trunk/v1/mcp" {
		ps.handlePageMCP(w, r)
		return
	}
	// Security middleware: CORS preflight, client authentication, CSRF origin.
	if ps.applyCORS(w, r) {
		return
	}
	if r.URL.Path == realtimePath {
		realtimeAuth(r)
	}
	if !ps.authenticate(w, r) {
		return
	}
	if !ps.checkOrigin(w, r) {
		return
	}
	if r.URL.Path == "/health" {
		ps.handleHealth(w, r)
		return
	}
	// llama-trunk REST API (versioned, separate location).
	if strings.HasPrefix(r.URL.Path, "/trunk/v1/") {
		ps.handleTrunk(w, r, strings.TrimPrefix(r.URL.Path, "/trunk/v1/"))
		return
	}
	if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
		ps.handleV1Models(w, r)
		return
	}
	if r.URL.Path == realtimePath {
		ps.handleRealtime(w, r)
		return
	}
	ps.handleProxy(w, r)
}

// handleTrunk dispatches the /trunk/v1 REST surface.
func (ps *ProxyServer) handleTrunk(w http.ResponseWriter, r *http.Request, sub string) {
	switch {
	case sub == "health" && r.Method == http.MethodGet:
		ps.handleHealth(w, r)
	case sub == "status" && r.Method == http.MethodGet:
		ps.handleStatus(w, r)
	case sub == "topology" && r.Method == http.MethodGet:
		ps.handleTopology(w, r)
	case sub == "loaded" && r.Method == http.MethodGet:
		ps.handleLoaded(w, r)
	case sub == "logs" && r.Method == http.MethodGet:
		ps.handleLogs(w, r)
	case strings.HasPrefix(sub, "logs/") && r.Method == http.MethodGet:
		ps.handleNodeLogs(w, r, strings.TrimPrefix(sub, "logs/"))
	case sub == "ui-session" && r.Method == http.MethodGet:
		ps.handleUISession(w, r)
	case strings.HasPrefix(sub, "ui/"):
		ps.handleNodeUI(w, r, strings.TrimPrefix(sub, "ui/"))
	default:
		writeJSONError(w, http.StatusNotFound, "unknown trunk endpoint")
	}
}

func (ps *ProxyServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
}

// handleStatus identifies the setup precisely.
func (ps *ProxyServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	depth := upstreamDepth(r)
	nodes := make([]map[string]any, 0, len(ps.cfg.Nodes))
	for i := range ps.cfg.Nodes {
		n := &ps.cfg.Nodes[i]
		info := map[string]any{"name": n.Name, "url": n.URL}
		if _, _, err := ps.ups.Models(r.Context(), n, depth); err != "" {
			info["reachable"] = false
		} else {
			info["reachable"] = true
		}
		nodes = append(nodes, info)
	}
	out := map[string]any{
		"name":     "llama-trunk",
		"version":  ps.version,
		"node":     map[string]any{"host": ps.cfg.Server.Host, "port": ps.cfg.Server.Port, "name": hostname},
		"ui":       ps.uiEnabled(),
		"topology": ps.cfg.Topology,
		"nodes":    nodes,
	}
	if ps.cfg.Default != nil {
		lb := map[string]any{"url": ps.cfg.Default.URL}
		if _, _, err := ps.ups.Models(r.Context(), ps.cfg.Default, depth); err == "" {
			lb["reachable"] = true
		} else {
			lb["reachable"] = false
		}
		out["default"] = lb
	}
	if ps.cfg.Description != "" {
		out["description"] = ps.cfg.Description
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// remoteHome reads a remote node's home models from its topology response.
// A switch reports them under "local"; a trunk under "default". Accept both.
func remoteHome(remote map[string]any) any {
	if v, ok := remote["default"]; ok {
		return v
	}
	return remote["local"]
}

// modelIDs extracts model id strings from catalog entries — the same shape
// the switch reports as loaded models under "local". Used for the plain-v1
// home fallback (a strata instance has no topology, but has a catalog).
func modelIDs(models []map[string]any) []string {
	ids := make([]string, 0, len(models))
	for _, m := range models {
		if id, ok := m["id"].(string); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// handleTopology reports this node, the home node's load/memory, and the
// remaining nodes' tree. A plain v1 node is reported with its kind, not an
// error.
func (ps *ProxyServer) handleTopology(w http.ResponseWriter, r *http.Request) {
	senderDepth := upstreamDepth(r)
	hostname, _ := os.Hostname()
	memory := readMemory(r.Context())
	out := map[string]any{
		"node": map[string]any{"host": ps.cfg.Server.Host, "port": ps.cfg.Server.Port, "name": hostname, "state": "up", "kind": "gateway", "host_memory": memory.host, "memory": memory.memInfo([]int{os.Getpid()})},
		"logs": ps.cfg.ExportLogs,
	}
	if ps.cfg.Description != "" {
		out["description"] = ps.cfg.Description
	}
	// Home backend: gateway load + memory when reported; otherwise (plain v1,
	// e.g. a single strata instance) fall back to its catalog models.
	if ps.cfg.Default != nil {
		out["homeUIName"] = ps.homeUIName()
		out["homeExec"] = ps.cfg.Default.Exec.set()
		if remote, err := ps.ups.Topology(r.Context(), ps.cfg.Default, senderDepth); err == "" {
			if kind, _ := remote["kind"].(string); kind != "v1" {
				out["default"] = remoteHome(remote)
				out["memory"] = remote["memory"]
			}
		}
		if _, ok := out["default"]; !ok {
			if models, _, err := ps.ups.Models(r.Context(), ps.cfg.Default, senderDepth); err == "" {
				out["default"] = modelIDs(models)
			}
		}
		if _, ok := out["default"]; ok {
			out["homeState"] = "up"
		} else {
			out["homeState"] = "down"
		}
		if ps.cfg.Default.Exec.set() {
			label := ps.cfg.Default.Name
			if label == "" {
				label = "default"
			}
			if pid := ps.sup.pidFor(label); pid > 0 {
				out["memory"] = memory.memInfo(memory.treePIDs(pid))
			}
		}
	}
	upstreams := make([]map[string]any, 0, len(ps.cfg.Nodes))
	for i := range ps.cfg.Nodes {
		up := &ps.cfg.Nodes[i]
		info := map[string]any{"name": up.Name, "url": up.URL, "exec": up.Exec.set()}
		if up.Exec.set() {
			info["logs"] = true
			if pid := ps.sup.pidFor(up.Name); pid > 0 {
				info["memory"] = memory.memInfo(memory.treePIDs(pid))
			}
		}
		switch {
		case senderDepth+1 > maxNodeDepth:
			info["state"] = "untested"
			info["error"] = fmt.Sprintf("depth limit (%d)", maxNodeDepth)
		default:
			remote, err := ps.ups.Topology(r.Context(), up, senderDepth)
			if err != "" {
				info["state"] = "down"
				info["error"] = err
			} else {
				info["state"] = "up"
				if kind, _ := remote["kind"].(string); kind == "v1" {
					info["kind"] = "v1"
					// plain v1 node: no topology, but show its catalog models
					if models, _, err := ps.ups.Models(r.Context(), up, senderDepth); err == "" {
						info["default"] = modelIDs(models)
					}
				} else {
					info["kind"] = "gateway"
					info["node"] = remote["node"]
					info["default"] = remoteHome(remote)
					info["logs"] = remote["logs"] == true
					if backend, _ := remote["memory"].(map[string]any); len(backend) > 0 {
						info["memory"] = backend
					}
					info["upstreams"] = remote["upstreams"]
				}
			}
		}
		upstreams = append(upstreams, info)
	}
	out["upstreams"] = upstreams
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// handleLoaded lists loaded models across all nodes.
func (ps *ProxyServer) handleLoaded(w http.ResponseWriter, r *http.Request) {
	data := make([]map[string]any, 0)
	for _, entry := range ps.catalogEntries(r.Context(), map[string]bool{}, upstreamDepth(r)) {
		if status, ok := entry["status"].(map[string]any); ok && status["value"] == "loaded" {
			data = append(data, map[string]any{"id": entry["id"], "status": "loaded", "via": entry["via"]})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

// resolveNode maps a model id to the node that serves it. A bare id goes
// to the home backend (local); "<node>/<model>" goes to that node, with
// the prefix stripped.
func (ps *ProxyServer) resolveNode(modelID string) (*UpstreamConfig, string, bool) {
	if idx := strings.Index(modelID, "/"); idx > 0 {
		if n := ps.ups.find(modelID[:idx]); n != nil {
			return n, modelID[idx+1:], true
		}
		return nil, "", false
	}
	if ps.cfg.Default != nil {
		return ps.cfg.Default, modelID, true
	}
	return nil, "", false
}

// nodeError writes the right 400 for a model the router cannot route.
func (ps *ProxyServer) nodeError(w http.ResponseWriter, modelID string) {
	if idx := strings.Index(modelID, "/"); idx > 0 {
		writeJSONError(w, http.StatusBadRequest,
			fmt.Sprintf("unknown node %q. Use GET /v1/models to list models.", modelID[:idx]))
		return
	}
	if ps.cfg.Default == nil {
		writeJSONError(w, http.StatusBadRequest, "no local backend configured")
		return
	}
	writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("unknown model %q", modelID))
}

// handleLogs relays the home backend's (local) log stream. The model logs
// live in the home switch, not the thin router, so the router proxies its
// /admin/logs SSE through. The endpoint must be enabled in the topology,
// and only loopback or directly connected subnet peers may use it.
func (ps *ProxyServer) handleLogs(w http.ResponseWriter, r *http.Request) {
	if !ps.cfg.ExportLogs {
		writeJSONError(w, http.StatusNotFound, "logs are disabled for this topology")
		return
	}
	if !isLocalPeer(r) {
		writeJSONError(w, http.StatusForbidden, "logs are available to local network peers only")
		return
	}
	if ps.cfg.Default == nil {
		// No home switch: model logs live in exec output, not in the router.
		if len(execTargets(ps.cfg)) > 0 {
			ps.sup.StreamLogs(w, r, "")
			return
		}
		// Bridge to a chained trunk that has its own exec logs.
		senderDepth := upstreamDepth(r)
		for i := range ps.cfg.Nodes {
			up := &ps.cfg.Nodes[i]
			remote, err := ps.ups.Topology(r.Context(), up, senderDepth)
			if err != "" {
				continue
			}
			if kind, _ := remote["kind"].(string); kind == "v1" {
				continue
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/trunk/v1/logs"
			ps.ups.Forward(w, r2, up, nil, "")
			return
		}
		writeJSONError(w, http.StatusServiceUnavailable, "no logs available")
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/admin/logs"
	ps.ups.Forward(w, r2, ps.cfg.Default, nil, "")
}

// handleNodeLogs streams one node's logs: a local `exec` node replays the
// filtered exec ring, a remote node bridges its own /trunk/v1/logs. Anything
// else is a 404 — the topology's per-node "logs" flag tells the UI which
// icons to show.
func (ps *ProxyServer) handleNodeLogs(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "missing node name")
		return
	}
	for i := range ps.cfg.Nodes {
		up := &ps.cfg.Nodes[i]
		if up.Name == name {
			if up.Exec.set() {
				ps.sup.StreamLogs(w, r, name)
				return
			}
			break
		}
	}
	up := ps.ups.find(name)
	if up == nil {
		writeJSONError(w, http.StatusNotFound, "unknown node "+strconv.Quote(name))
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/trunk/v1/logs"
	ps.ups.Forward(w, r2, up, nil, "")
}

func isLocalPeer(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var network *net.IPNet
			_, network, err = net.ParseCIDR(addr.String())
			if err == nil && network.Contains(ip) {
				return true
			}
		}
	}
	return false
}

// ── Catalog ──────────────────────────────────

func upstreamDepth(r *http.Request) int {
	depth, err := strconv.Atoi(r.Header.Get("X-Upstream-Depth"))
	if err != nil || depth < 0 {
		return 0
	}
	return depth
}

// catalogEntries fetches catalogs concurrently and merges them in config
// order, with the home backend first. Failed fetches contribute no models.
func (ps *ProxyServer) catalogEntries(ctx context.Context, taken map[string]bool, senderDepth int) []map[string]any {
	type catalog struct {
		models []map[string]any
		kind   string
		err    string
	}
	var home catalog
	nodes := make([]catalog, len(ps.cfg.Nodes))
	var fetches sync.WaitGroup
	fetch := func(node *UpstreamConfig, result *catalog) {
		fetches.Go(func() {
			result.models, result.kind, result.err = ps.ups.Models(ctx, node, senderDepth)
		})
	}
	if ps.cfg.Default != nil {
		fetch(ps.cfg.Default, &home)
	}
	for i := range ps.cfg.Nodes {
		fetch(&ps.cfg.Nodes[i], &nodes[i])
	}
	fetches.Wait()

	var out []map[string]any
	// Home backend: bare ids, via "default".
	if ps.cfg.Default != nil {
		models, kind, err := home.models, home.kind, home.err
		if err != "" {
			ps.logger.Printf("default: %s", err)
		} else {
			for _, m := range models {
				id, _ := m["id"].(string)
				if id == "" || taken[id] {
					continue
				}
				taken[id] = true
				entry := copyEntry(m)
				entry["object"] = "model"
				if _, ok := entry["owned_by"]; !ok {
					entry["owned_by"] = "default"
				}
				entry["via"] = "default"
				if _, ok := entry["kind"]; !ok {
					entry["kind"] = kind
				}
				out = append(out, entry)
			}
		}
	}
	for i := range ps.cfg.Nodes {
		n := &ps.cfg.Nodes[i]
		models, kind, err := nodes[i].models, nodes[i].kind, nodes[i].err
		if err != "" {
			ps.logger.Printf("node %s: %s", n.Name, err)
			continue
		}
		for _, m := range models {
			id, _ := m["id"].(string)
			if id == "" {
				continue
			}
			prefixed := n.Name + "/" + id
			if taken[prefixed] {
				continue
			}
			taken[prefixed] = true
			entry := copyEntry(m)
			entry["id"] = prefixed
			entry["object"] = "model"
			entry["owned_by"] = "node:" + n.Name
			if childVia, ok := entry["via"].(string); ok && childVia != "" {
				entry["via"] = n.Name + "/" + childVia
			} else {
				entry["via"] = n.Name
			}
			if _, ok := entry["kind"]; !ok {
				entry["kind"] = kind
			}
			out = append(out, entry)
		}
	}
	return out
}

func copyEntry(m map[string]any) map[string]any {
	entry := make(map[string]any, len(m))
	for k, v := range m {
		entry[k] = v
	}
	return entry
}

func (ps *ProxyServer) handleV1Models(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	models := ps.catalogEntries(r.Context(), map[string]bool{}, upstreamDepth(r))
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": models})
}

// ── Inference proxy ──────────────────────────

func (ps *ProxyServer) handleProxy(w http.ResponseWriter, r *http.Request) {
	if !ps.cfg.forwardPathAllowed(r.URL.Path) {
		writeJSONError(w, http.StatusForbidden,
			fmt.Sprintf("path %s is not available through llama-trunk", r.URL.Path))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 100<<20)
	var bodyBytes []byte
	var err error
	if r.Body != nil {
		bodyBytes, err = readAllSized(r.Body, r.ContentLength)
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				http.Error(w, "request body too large (100MB limit)", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "failed to read request body", http.StatusBadRequest)
			}
			return
		}
		r.Body.Close()
	}
	var modelID, boundary string
	if r.URL.Path == "/v1/audio/transcriptions" || r.URL.Path == "/audio/transcriptions" {
		mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType == "multipart/form-data" {
			boundary = params["boundary"]
			if boundary == "" {
				writeJSONError(w, http.StatusBadRequest, "missing multipart boundary")
				return
			}
		}
	}
	if boundary != "" {
		modelID, err = extractMultipartModel(bodyBytes, boundary)
	} else {
		modelID, err = extractModel(bodyBytes)
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("could not determine model: %v", err))
		return
	}
	up, stripped, ok := ps.resolveNode(modelID)
	if !ok {
		ps.nodeError(w, modelID)
		return
	}
	if boundary != "" {
		if stripped == "" {
			writeJSONError(w, http.StatusBadRequest, "missing model name after node prefix")
			return
		}
		if stripped != modelID {
			var contentType string
			bodyBytes, contentType, err = rewriteMultipartModel(bodyBytes, boundary, stripped)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("could not rewrite multipart body: %v", err))
				return
			}
			r.Header.Set("Content-Type", contentType)
		}
		stripped = "" // The multipart body is ready to forward without a JSON rewrite.
	}
	if r.URL.Path == "/v1/audio/speech" && up.PiperPath != "" {
		ps.forwardPiper(w, r, up, bodyBytes, stripped)
		return
	}
	ps.ups.Forward(w, r, up, bodyBytes, stripped)
}

// ── Helpers ──────────────────────────────────

func readAllSized(r io.Reader, size int64) ([]byte, error) {
	var buf bytes.Buffer
	if size > 0 {
		buf.Grow(int(min(size, 16<<20)) + bytes.MinRead)
	}
	_, err := buf.ReadFrom(r)
	return buf.Bytes(), err
}

func extractModel(body []byte) (string, error) {
	if f, ok := scanRequest(body); ok && f.model != "" {
		return f.model, nil
	}
	var partial struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &partial); err != nil {
		return "", fmt.Errorf("invalid JSON body: %w", err)
	}
	if partial.Model == "" {
		return "", fmt.Errorf("missing or empty 'model' field in request body")
	}
	return partial.Model, nil
}

func writeJSONError(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": message})
}

func isHopByHop(header string) bool {
	switch strings.ToLower(header) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization",
		"te", "trailers", "transfer-encoding", "upgrade":
		return true
	}
	return false
}
