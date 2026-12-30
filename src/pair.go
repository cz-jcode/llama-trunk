package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/term"
)

func pairNodes(path string) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return fmt.Errorf("pairing skipped: run in an interactive terminal with both stdin and stdout attached")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return err
	}
	// Allow pairing the first node into an empty topology.
	if err := cfg.resolveTopology(); err != nil {
		return err
	}
	fmt.Printf("Listening for LAN routers for 5 seconds (topology %q)...\n", cfg.Topology)
	nodes, err := discover(cfg.Server.Port)
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		fmt.Println("No routers found.")
		return nil
	}
	in := bufio.NewScanner(os.Stdin)
	ask := func(prompt string) (string, error) {
		fmt.Print(prompt)
		if !in.Scan() {
			return "", fmt.Errorf("input closed")
		}
		return strings.TrimSpace(in.Text()), nil
	}
	failed := 0
	for _, node := range nodes {
		variable := "LLAMA_TRUNK_" + strings.ReplaceAll(strings.ToUpper(node.Name), "-", "_") + "_TOKEN"
		fmt.Printf("\n%s at %s\n", node.Name, node.URL)
		if alreadyConfigured(&cfg, node) || bytes.Contains(data, []byte("$"+variable)) || bytes.Contains(data, []byte("${"+variable+"}")) {
			fmt.Println("Skipping existing name, address or token variable.")
			continue
		}
		key, proceed, err := preparePair(&node, variable, ask)
		if err != nil {
			return err
		}
		if !proceed {
			continue
		}
		if err := verifyPair(node, key); err != nil {
			failed++
			fmt.Printf("Cannot pair %s: %v\n", node.Name, err)
			continue
		}
		node.APIKey = "$" + variable
		updated, err := savePairedNode(path, data, cfg.Topology, node)
		if err != nil {
			return err
		}
		data = updated
		cfg.Nodes = append(cfg.Nodes, node)
		fmt.Printf("Added %s to %s.\n", node.Name, path)
		if err := offerProfile(variable, key, ask); err != nil {
			fmt.Printf("Profile setup skipped: %v\n", err)
			fmt.Printf("Set %s in your shell or service environment and restart the router.\n", variable)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d node(s) failed verification", failed)
	}
	return nil
}

func preparePair(node *UpstreamConfig, variable string, ask func(string) (string, error)) (key string, proceed bool, err error) {
	answer, err := ask("Verify this address independently. Trust it and add this node? [y/N] ")
	if err != nil || (!strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes")) {
		return "", false, err
	}
	node.CAFile, err = ask("Trusted CA PEM path (Enter for system roots): ")
	if err != nil {
		return "", false, err
	}
	if key := os.Getenv(variable); key != "" {
		answer, err := ask("Send the existing $" + variable + " to " + node.URL + "? [y/N] ")
		return key, strings.EqualFold(answer, "y"), err
	}
	fmt.Print("Remote API key (hidden): ")
	secret, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return "", false, fmt.Errorf("cannot read key for %s: %w", variable, err)
	}
	return string(secret), true, nil
}

func alreadyConfigured(cfg *Config, node UpstreamConfig) bool {
	if cfg.Default != nil && strings.TrimRight(cfg.Default.URL, "/") == node.URL {
		return true
	}
	for _, up := range cfg.Nodes {
		if up.Name == node.Name || strings.TrimRight(up.URL, "/") == node.URL {
			return true
		}
	}
	return false
}

func verifyPair(node UpstreamConfig, key string) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("empty API key")
	}
	base, err := NewUpstreamManager(nil).clientFor(&node)
	if err != nil {
		return err
	}
	client := *base
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	// The public /health endpoint cannot prove the token works.
	for _, want := range []int{http.StatusUnauthorized, http.StatusOK} {
		req, err := http.NewRequest(http.MethodGet, node.URL+"/trunk/v1/health", nil)
		if err != nil {
			return err
		}
		if want == http.StatusOK {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			return fmt.Errorf("expected HTTP %d, got %d", want, resp.StatusCode)
		}
	}
	return nil
}

func savePairedNode(path string, original []byte, topology string, node UpstreamConfig) ([]byte, error) {
	updated, err := appendNode(original, topology, node)
	if err != nil {
		return nil, err
	}
	if _, err := parseConfig(path, updated); err != nil {
		return nil, err
	}
	if err := replaceConfig(path, original, updated); err != nil {
		return nil, err
	}
	return updated, nil
}

// Edit the original YAML tree so expanded secrets and defaults never reach disk.
func appendNode(data []byte, topology string, node UpstreamConfig) ([]byte, error) {
	var doc yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	if decoder.Decode(new(yaml.Node)) != io.EOF {
		return nil, fmt.Errorf("expected a single YAML document")
	}
	if len(doc.Content) != 1 {
		return nil, fmt.Errorf("empty config")
	}
	nodes, err := editableNodes(doc.Content[0], topology)
	if err != nil {
		return nil, err
	}
	entry := map[string]string{"name": node.Name, "url": node.URL, "api_key": node.APIKey}
	if node.CAFile != "" {
		entry["ca_file"] = node.CAFile
	}
	var item yaml.Node
	if err := item.Encode(entry); err != nil {
		return nil, err
	}
	nodes.Content = append(nodes.Content, &item)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
}

func editableNodes(root *yaml.Node, topology string) (*yaml.Node, error) {
	parent := root
	for _, field := range []string{"topologies", topology} {
		child, err := editableField(parent, field)
		if err != nil {
			return nil, err
		}
		if child == nil {
			return nil, fmt.Errorf("missing %q", field)
		}
		parent = child
	}
	nodes, err := editableField(parent, "nodes")
	if err != nil {
		return nil, err
	}
	if nodes == nil {
		nodes = &yaml.Node{Kind: yaml.SequenceNode}
		parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "nodes"}, nodes)
	}
	if nodes.Anchor != "" || (nodes.Kind != yaml.SequenceNode && nodes.Tag != "!!null") {
		return nil, fmt.Errorf("expected an unshared nodes list")
	}
	if nodes.Tag == "!!null" {
		*nodes = yaml.Node{Kind: yaml.SequenceNode}
	}
	return nodes, nil
}

// Refuse shared or merged mappings rather than changing other users of the same YAML values.
func editableField(mapping *yaml.Node, field string) (*yaml.Node, error) {
	if mapping.Kind != yaml.MappingNode || mapping.Anchor != "" {
		return nil, fmt.Errorf("expected an unshared mapping before %q", field)
	}
	var value *yaml.Node
	for i := 0; i < len(mapping.Content); i += 2 {
		key := mapping.Content[i]
		if key.Tag == "!!merge" {
			return nil, fmt.Errorf("cannot edit merged mappings")
		}
		if key.Value == field {
			value = mapping.Content[i+1]
		}
	}
	return value, nil
}

func replaceConfig(path string, original, updated []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".pair-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(updated)
	if err == nil {
		err = f.Chmod(info.Mode().Perm())
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	latest, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(latest, original) {
		return fmt.Errorf("config changed during pairing, try again")
	}
	return os.Rename(f.Name(), path)
}
