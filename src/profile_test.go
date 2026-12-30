//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfferProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/bash")
	const variable = "LLAMA_TRUNK_GPU_A_TOKEN"
	const key = "test'$(echo unsafe) $HOME `echo unsafe` \\"
	profile := filepath.Join(home, ".bashrc")
	file := filepath.Join(home, ".config", "llama-trunk", variable+".env")
	answer := ""
	ask := func(prompt string) (string, error) {
		if strings.Contains(prompt, key) || !strings.Contains(prompt, profile) || !strings.Contains(prompt, variable) {
			t.Fatal("unexpected profile prompt")
		}
		return answer, nil
	}
	if err := offerProfile(variable, key, ask); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{profile, file} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("declining should leave files untouched")
		}
	}
	if err := os.WriteFile(profile, []byte("export KEEP=ok"), 0644); err != nil {
		t.Fatal(err)
	}
	answer = "yes"
	if err := offerProfile(variable, key, ask); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("expected a private token file", err)
	}
	data, err := os.ReadFile(profile)
	if err != nil || strings.Contains(string(data), key) {
		t.Fatal("expected a profile without the secret", err)
	}
	if err := offerProfile(variable, "different", ask); err == nil {
		t.Fatal("overwrote existing token")
	}
	cmd := exec.Command("sh", "-c", `. "$HOME/.bashrc" && test "$KEEP" = ok && test "$LLAMA_TRUNK_GPU_A_TOKEN" = "$EXPECTED"`)
	cmd.Env = []string{"HOME=" + home, "EXPECTED=" + key}
	if err := cmd.Run(); err != nil {
		t.Fatal("reloaded token mismatch", err)
	}
}
