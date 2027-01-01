package main

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// ── Config types ─────────────────────────────

// Config is the whole llama-trunk configuration. A config holds one or more
// topologies; a process selects one with the TOPOLOGY environment variable.
// (One config may be shared across machines, each picking its topology, or
// each machine may keep its own config — either works.) The router is a thin
// front: it owns the public surface (TLS, client tokens, CORS, chat UI) and
// routes inference to the nodes of the active topology. It holds no model
// lifecycle.
type Config struct {
	Server ServerConfig `yaml:"server"`
	UI     UIConfig     `yaml:"ui"`

	// Topologies maps a topology name to its config. Exactly one topology is
	// active per process, chosen by $TOPOLOGY (default "main").
	Topologies map[string]Topology `yaml:"topologies"`

	// Description states precisely what this deployment is; reported by
	// GET /trunk/v1/status.
	Description string `yaml:"description"`

	// Resolved at load from the active topology.
	Topology   string           `yaml:"-"`
	Default    *UpstreamConfig  `yaml:"-"`
	Nodes      []UpstreamConfig `yaml:"-"`
	ExportLogs bool             `yaml:"-"`
}

// Topology is one machine's network shape. Default is the optional home
// backend; its models are served bare (no prefix). Nodes are the chained
// upstreams; their models are namespaced "<name>/<model>".
type Topology struct {
	Default *UpstreamConfig  `yaml:"default"`
	Nodes   []UpstreamConfig `yaml:"nodes"`
	// ExportLogs exposes /trunk/v1/logs (disabled by default).
	ExportLogs bool `yaml:"export_logs"`
}

type ClientKey struct {
	Description string `yaml:"description"`
	Key         string `yaml:"key"`
}

type ServerConfig struct {
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`

	DiscoveryName string `yaml:"discovery_name"`
	Host          string `yaml:"host"`
	Port          int    `yaml:"port"`

	// The scalar and list forms of server.api_key are mutually exclusive.
	APIKey  string      `yaml:"-"`
	APIKeys []ClientKey `yaml:"-"`
	// PageReader exposes the read-only MCP tool. Unset means enabled with a token.
	PageReader *bool `yaml:"page_reader"`

	CORSAllowOrigins     []string `yaml:"cors_allow_origins"`
	CORSAllowCredentials bool     `yaml:"cors_allow_credentials"`
	CORSPreflightMaxAge  int      `yaml:"cors_preflight_max_age"`

	// ForwardPaths overrides the built-in list of inference paths the
	// router forwards. Empty uses defaultForwardPaths.
	ForwardPaths []string `yaml:"forward_paths"`
}

// Only the public listener accepts a list. Each upstream sends one token.
func (s *ServerConfig) UnmarshalYAML(n *yaml.Node) error {
	type plain ServerConfig
	var raw struct {
		Fields plain     `yaml:",inline"`
		Key    yaml.Node `yaml:"api_key"`
	}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	*s = ServerConfig(raw.Fields)
	key := &raw.Key
	if key.Kind == yaml.AliasNode {
		key = key.Alias
	}
	switch key.Kind {
	case 0:
		return nil
	case yaml.ScalarNode:
		if key.Tag != "!!str" {
			return fmt.Errorf("server.api_key must be a string or list")
		}
		s.APIKey = key.Value
	case yaml.SequenceNode:
		if len(key.Content) == 0 {
			return fmt.Errorf("server.api_key must contain at least one key")
		}
		for i, entry := range key.Content {
			if entry.Kind == yaml.AliasNode {
				entry = entry.Alias
			}
			var client ClientKey
			switch entry.Kind {
			case yaml.ScalarNode:
				if entry.Tag != "!!str" {
					return fmt.Errorf("server.api_key[%d] must be a string or key mapping", i)
				}
				client.Key = entry.Value
			case yaml.MappingNode:
				if err := entry.Decode(&client); err != nil {
					return fmt.Errorf("invalid server.api_key[%d]", i)
				}
			default:
				return fmt.Errorf("invalid server.api_key[%d]", i)
			}
			s.APIKeys = append(s.APIKeys, client)
		}
	default:
		return fmt.Errorf("server.api_key must be a string or list")
	}
	return nil
}

type SpeechOption struct {
	Model       string `yaml:"model" json:"model"`
	Voice       string `yaml:"voice" json:"voice"`
	Description string `yaml:"description" json:"description,omitempty"`
}

type UIConfig struct {
	// Enabled toggles the chat UI. Unset means true.
	Enabled *bool  `yaml:"enabled"`
	HTML    string `yaml:"html"`
	Assets  string `yaml:"assets"`
	// TranscriptionModel enables audio transcription controls for this model ID.
	TranscriptionModel string `yaml:"transcription_model"`
	// SpeechModel adds a spoken turn alongside dictation when both models are set.
	SpeechModel       string         `yaml:"speech_model"`
	SpeechVoice       string         `yaml:"speech_voice"`
	SpeechDescription string         `yaml:"speech_description"`
	SpeechOptions     []SpeechOption `yaml:"speech_options"`
	// Nil selects the default pause. Zero keeps manual submission.
	SpeechSilenceMS *int `yaml:"speech_silence_ms"`
}

func (s ServerConfig) hasClientKeys() bool {
	return s.APIKey != "" || len(s.APIKeys) > 0
}

func (s ServerConfig) pageReaderEnabled() bool {
	return s.hasClientKeys() && (s.PageReader == nil || *s.PageReader)
}

func (u UIConfig) enabled() bool {
	return u.Enabled == nil || *u.Enabled
}

// UpstreamConfig is one node: the home backend (`default`) or a chained
// upstream. Name becomes the model prefix ("<name>/<model id>").
type UpstreamConfig struct {
	Enabled *bool  `yaml:"enabled,omitempty"`
	Name    string `yaml:"name"`
	URL     string `yaml:"url"`
	APIKey  string `yaml:"api_key"`

	// Exec is the executable (a binary or script) that runs this node. The
	// router spawns it at start, relays its stdout/stderr to the log, and
	// kills the whole process tree on shutdown. Optional: a node without Exec
	// is a remote server reached by URL only. A string runs via the platform
	// shell; an argument list launches the executable directly.
	Exec ExecSpec `yaml:"exec"`

	// Retries is how often an `exec` process is restarted after it exits
	// (crash), with a short delay between attempts. 0 (default) means one
	// run: an exit is logged and left alone. Shutdown stops the loop.
	Retries int `yaml:"retries"`

	// CAFile is a PEM bundle of extra trusted roots for this node's HTTPS
	// certificate (a private CA). System roots stay trusted. Ignored when
	// Insecure is set.
	CAFile string `yaml:"ca_file"`
	// CacheSeconds is how long a fetched catalog is reused (default 5).
	CacheSeconds int `yaml:"cache_seconds"`
	// TimeoutSeconds caps one catalog fetch (default 5).
	TimeoutSeconds int `yaml:"timeout_seconds"`
	// Insecure skips TLS certificate verification, for LAN nodes with
	// self-signed certs.
	Insecure bool `yaml:"insecure"`
	// PiperPath adapts OpenAI speech requests to a native Piper HTTP server.
	PiperPath string `yaml:"piper_path"`
}

// Read enabled first so an inactive node can keep incomplete settings.
func (u *UpstreamConfig) UnmarshalYAML(n *yaml.Node) error {
	var flag struct {
		Enabled *bool `yaml:"enabled"`
	}
	if err := n.Decode(&flag); err != nil {
		return err
	}
	if flag.Enabled != nil && !*flag.Enabled {
		*u = UpstreamConfig{Enabled: flag.Enabled}
		return nil
	}
	type plain UpstreamConfig
	return n.Decode((*plain)(u))
}

func (u *UpstreamConfig) enabled() bool {
	return u != nil && (u.Enabled == nil || *u.Enabled)
}

// ExecSpec holds a shell command string or an argument list for a direct launch.
type ExecSpec struct {
	Args  []string
	Shell bool
}

func (e *ExecSpec) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		e.Shell = true
		e.Args = []string{n.Value}
		return nil
	case yaml.SequenceNode:
		e.Shell = false
		return n.Decode(&e.Args)
	default:
		return fmt.Errorf("exec must be a string or a list of strings")
	}
}

// set reports whether an executable is configured.
func (e ExecSpec) set() bool { return len(e.Args) > 0 }

// ── Loading ──────────────────────────────────

const defaultCORSPreflightMaxAge = 600
const defaultTopology = "main"

// LoadConfig reads, expands secrets into, defaults, resolves the active
// topology and validates a config.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseConfig(path, data)
}

func parseConfig(path string, data []byte) (*Config, error) {
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	cfg.applyDefaults()
	if err := cfg.resolveTopology(); err != nil {
		return nil, err
	}
	// Secrets come from the environment, not the file.
	cfg.Server.APIKey = expandSecret(cfg.Server.APIKey)
	for i, client := range cfg.Server.APIKeys {
		cfg.Server.APIKeys[i].Key = expandSecret(client.Key)
	}
	if cfg.Default != nil {
		cfg.Default.APIKey = expandSecret(cfg.Default.APIKey)
	}
	for i := range cfg.Nodes {
		cfg.Nodes[i].APIKey = expandSecret(cfg.Nodes[i].APIKey)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) applyDefaults() {
	if c.Server.Host == "" {
		c.Server.Host = "0.0.0.0"
	}
	if c.Server.CORSPreflightMaxAge == 0 {
		c.Server.CORSPreflightMaxAge = defaultCORSPreflightMaxAge
	}
}

// resolveTopology picks the active topology from $TOPOLOGY (default "main"),
// falling back to the only topology when there is exactly one.
func (c *Config) resolveTopology() error {
	name := os.Getenv("TOPOLOGY")
	if name == "" {
		name = defaultTopology
	}
	t, ok := c.Topologies[name]
	if !ok && len(c.Topologies) == 1 {
		for key, only := range c.Topologies {
			name, t = key, only
		}
	} else if !ok {
		names := make([]string, 0, len(c.Topologies))
		for k := range c.Topologies {
			names = append(names, k)
		}
		sort.Strings(names)
		return fmt.Errorf("topology %q not found; available: %s (set $TOPOLOGY)", name, strings.Join(names, ", "))
	}
	c.Topology, c.ExportLogs = name, t.ExportLogs
	c.Default, c.Nodes = nil, nil
	if t.Default.enabled() {
		c.Default = t.Default
	}
	for _, node := range t.Nodes {
		if node.enabled() {
			c.Nodes = append(c.Nodes, node)
		}
	}
	return nil
}

// expandSecret resolves a leading "$VAR" (or "${VAR}") against the
// environment; any other value is returned unchanged.
func expandSecret(v string) string {
	if strings.HasPrefix(v, "$") {
		return os.ExpandEnv(v)
	}
	return v
}

// ── Validation ───────────────────────────────

// Validate checks the config for logical errors and returns the first
// issue found.
func (c *Config) Validate() error {
	if ms := c.UI.SpeechSilenceMS; ms != nil && *ms < 0 {
		return fmt.Errorf("ui.speech_silence_ms must be non-negative")
	}
	for i, option := range c.UI.SpeechOptions {
		if strings.TrimSpace(option.Model) == "" {
			return fmt.Errorf("ui.speech_options[%d] needs a model", i)
		}
	}
	seenKeys := make(map[string]bool, len(c.Server.APIKeys))
	for i, client := range c.Server.APIKeys {
		if client.Key == "" || strings.TrimSpace(client.Key) != client.Key || strings.ContainsAny(client.Key, "\r\n") {
			return fmt.Errorf("server.api_key[%d] is empty or invalid, check the environment", i)
		}
		if seenKeys[client.Key] {
			return fmt.Errorf("server.api_key[%d] duplicates another client key", i)
		}
		seenKeys[client.Key] = true
	}
	if name := c.Server.DiscoveryName; name != "" {
		if !discoveryName.MatchString(name) {
			return fmt.Errorf("invalid server.discovery_name")
		}
		if c.Server.TLSCert == "" || !c.Server.hasClientKeys() {
			return fmt.Errorf("server.discovery_name requires HTTPS and a client key")
		}
	}
	if c.Server.PageReader != nil && *c.Server.PageReader && !c.Server.hasClientKeys() {
		return fmt.Errorf("server.page_reader requires server.api_key")
	}
	if (c.Server.TLSCert == "") != (c.Server.TLSKey == "") {
		return fmt.Errorf("server.tls_cert and server.tls_key must be set together")
	}
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port %d out of range", c.Server.Port)
	}
	for _, p := range c.Server.ForwardPaths {
		if !strings.HasPrefix(p, "/") {
			return fmt.Errorf("forward_paths entry %q must start with \"/\"", p)
		}
	}
	if c.Default == nil && len(c.Nodes) == 0 {
		return fmt.Errorf("topology %q has no default backend and no nodes", c.Topology)
	}
	if c.Default != nil {
		if err := validateDefault(c.Default); err != nil {
			return fmt.Errorf("topology %q default: %w", c.Topology, err)
		}
	}
	seen := make(map[string]bool, len(c.Nodes))
	for i := range c.Nodes {
		if err := validateNode(&c.Nodes[i], fmt.Sprintf("topology %q nodes[%d]", c.Topology, i)); err != nil {
			return err
		}
		if seen[c.Nodes[i].Name] {
			return fmt.Errorf("duplicate node name: %s", c.Nodes[i].Name)
		}
		seen[c.Nodes[i].Name] = true
	}
	return nil
}

func validatePiperPath(u *UpstreamConfig) error {
	if u.PiperPath != "" && u.PiperPath != "/" && u.PiperPath != "/synthesize" {
		return fmt.Errorf("invalid piper_path %q, expected / or /synthesize", u.PiperPath)
	}
	return nil
}

// validateDefault checks the optional home backend. Its name is optional;
// models are served bare, so the name only labels.
func validateDefault(u *UpstreamConfig) error {
	if u.URL == "" {
		return fmt.Errorf("needs a url")
	}
	if !strings.HasPrefix(u.URL, "http://") && !strings.HasPrefix(u.URL, "https://") {
		return fmt.Errorf("url must start with http:// or https://")
	}
	if u.CAFile != "" {
		if _, err := loadCARoots(u.CAFile); err != nil {
			return err
		}
	}
	return validatePiperPath(u)
}

func validateNode(u *UpstreamConfig, where string) error {
	if u.Name == "" {
		return fmt.Errorf("%s needs a name", where)
	}
	if strings.Contains(u.Name, "/") {
		return fmt.Errorf("node name %q must not contain \"/\"", u.Name)
	}
	if u.URL == "" {
		return fmt.Errorf("node %s needs a url", u.Name)
	}
	if !strings.HasPrefix(u.URL, "http://") && !strings.HasPrefix(u.URL, "https://") {
		return fmt.Errorf("node %s url must start with http:// or https://", u.Name)
	}
	if u.CAFile != "" {
		if _, err := loadCARoots(u.CAFile); err != nil {
			return fmt.Errorf("node %s: %w", u.Name, err)
		}
	}
	return validatePiperPath(u)
}
