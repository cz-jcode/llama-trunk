package main

import (
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestExecSpecParsing(t *testing.T) {
	// String form → run via sh -c (shell parses args).
	var s struct {
		Exec ExecSpec `yaml:"exec"`
	}
	if err := yaml.Unmarshal([]byte(`exec: python3 -m srv --port 1`), &s); err != nil {
		t.Fatal(err)
	}
	if !s.Exec.Shell {
		t.Error("string form should be shell")
	}
	if len(s.Exec.Args) != 1 || s.Exec.Args[0] != "python3 -m srv --port 1" {
		t.Errorf("string args = %v", s.Exec.Args)
	}
	if !s.Exec.set() {
		t.Error("set() should be true for string form")
	}

	// Array form → exec'd directly (argv list).
	var a struct {
		Exec ExecSpec `yaml:"exec"`
	}
	if err := yaml.Unmarshal([]byte(`exec: [python3, -m, srv]`), &a); err != nil {
		t.Fatal(err)
	}
	if a.Exec.Shell {
		t.Error("array form should not be shell")
	}
	if len(a.Exec.Args) != 3 || a.Exec.Args[0] != "python3" || a.Exec.Args[2] != "srv" {
		t.Errorf("array args = %v", a.Exec.Args)
	}

	// Empty → not set.
	var empty ExecSpec
	if empty.set() {
		t.Error("empty ExecSpec should not be set()")
	}

	// A mapping is neither form → error.
	var bad struct {
		Exec ExecSpec `yaml:"exec"`
	}
	if err := yaml.Unmarshal([]byte(`exec: {a: b}`), &bad); err == nil {
		t.Error("mapping exec should be rejected")
	}
}

func TestExecTargets(t *testing.T) {
	cfg := &Config{
		Default: &UpstreamConfig{URL: "http://d", Exec: ExecSpec{Args: []string{"dbin"}}},
		Nodes: []UpstreamConfig{
			{Name: "w", URL: "http://w", Exec: ExecSpec{Args: []string{"wbin"}, Shell: true}},
			{Name: "n", URL: "http://n"}, // no exec → skipped
		},
	}
	got := execTargets(cfg)
	if len(got) != 2 {
		t.Fatalf("targets = %+v", got)
	}
	// Default has no name → label "default", direct exec.
	if got[0].label != "default" || got[0].shell || len(got[0].args) != 1 || got[0].args[0] != "dbin" {
		t.Errorf("default target = %+v", got[0])
	}
	if got[1].label != "w" || !got[1].shell || got[1].args[0] != "wbin" {
		t.Errorf("w target = %+v", got[1])
	}
}

func TestExecTargetsDefaultName(t *testing.T) {
	cfg := &Config{Default: &UpstreamConfig{Name: "home", URL: "http://d", Exec: ExecSpec{Args: []string{"x"}}}}
	got := execTargets(cfg)
	if len(got) != 1 || got[0].label != "home" {
		t.Errorf("label = %+v", got)
	}
}
