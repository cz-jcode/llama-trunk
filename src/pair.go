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
		answer, err := ask("Verify this address independently. Trust it and add this node? [y/N] ")
		if err != nil {
			return err
		}
		if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			continue
		}
		node.CAFile, err = ask("Trusted CA PEM path (Enter for system roots): ")
		if err != nil {
			return err
		}
		key := os.Getenv(variable)
		if key != "" {
			answer, err = ask("Send the existing $" + variable + " to " + node.URL + "? [y/N] ")
			if err != nil {
				return err
			}
			if !strings.EqualFold(answer, "y") {
				continue
			}
		} else {
			fmt.Print("Remote API key (hidden): ")
			secret, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Println()
			if err != nil {
				return fmt.Errorf("cannot read key for %s: %w", variable, err)
			}
			key = string(secret)
		}
		if err := verifyPair(node, key); err != nil {
			failed++
			fmt.Printf("Cannot pair %s: %v\n", node.Name, err)
			continue
		}
		node.APIKey = "$" + variable
		updated, err := appendNode(data, cfg.Topology, node)
		if err != nil {
			return err
		}
		if _, err := parseConfig(path, updated); err != nil {
			return err
		}
		if err := replaceConfig(path, data, updated); err != nil {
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
	current := doc.Content[0]
	for _, field := range []string{"topologies", topology, "nodes"} {
		if current.Kind != yaml.MappingNode || current.Anchor != "" {
			return nil, fmt.Errorf("expected an unshared mapping before %q", field)
		}
		var next *yaml.Node
		for i := 0; i < len(current.Content); i += 2 {
			if current.Content[i].Tag == "!!merge" {
				return nil, fmt.Errorf("cannot edit merged mappings")
			}
			if current.Content[i].Value == field {
				next = current.Content[i+1]
			}
		}
		if next == nil {
			if field != "nodes" {
				return nil, fmt.Errorf("missing %q", field)
			}
			next = &yaml.Node{Kind: yaml.SequenceNode}
			current.Content = append(current.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "nodes"}, next)
		}
		current = next
	}
	if current.Anchor != "" || (current.Kind != yaml.SequenceNode && current.Tag != "!!null") {
		return nil, fmt.Errorf("expected an unshared nodes list")
	}
	if current.Tag == "!!null" {
		*current = yaml.Node{Kind: yaml.SequenceNode}
	}
	entry := map[string]string{"name": node.Name, "url": node.URL, "api_key": node.APIKey}
	if node.CAFile != "" {
		entry["ca_file"] = node.CAFile
	}
	var item yaml.Node
	if err := item.Encode(entry); err != nil {
		return nil, err
	}
	current.Content = append(current.Content, &item)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), enc.Close()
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
