package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func shellProfile(home string) string {
	switch filepath.Base(os.Getenv("SHELL")) {
	case "bash":
		return filepath.Join(home, ".bashrc")
	case "zsh":
		dir := os.Getenv("ZDOTDIR")
		if dir == "" {
			dir = home
		}
		return filepath.Join(dir, ".zshrc")
	case "sh", "dash", "ksh":
		return filepath.Join(home, ".profile")
	}
	return ""
}

// Keep the token out of potentially shared or version-controlled dotfiles.
func offerProfile(variable, key string, ask func(string) (string, error)) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	profile := shellProfile(home)
	if profile == "" {
		return fmt.Errorf("unknown shell profile for %q", os.Getenv("SHELL"))
	}
	file := filepath.Join(home, ".config", "llama-trunk", variable+".env")
	answer, err := ask(fmt.Sprintf("Save %s in plaintext in %q (0600) and load it from %q? [y/N] ", variable, file, profile))
	if err != nil {
		return err
	}
	if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		fmt.Printf("Profile unchanged. If needed, add this to your profile or service environment and restart the router:\n  export %s='<remote API key>'\n", variable)
		return nil
	}
	if err := saveProfileKey(profile, file, variable, key); err != nil {
		return err
	}
	fmt.Printf("%s will be available after reloading your profile. Run this in your shell, then restart the router:\n  . %s\n", variable, shellQuote(profile))
	return nil
}

func saveProfileKey(profile, file, variable, key string) error {
	if strings.ContainsAny(key, "\r\n\x00") {
		return fmt.Errorf("invalid token")
	}
	if info, err := os.Lstat(profile); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("expected a regular profile file at %q", profile)
		}
		data, err := os.ReadFile(profile)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), variable) {
			return fmt.Errorf("%s already appears in %q", variable, profile)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "export %s=%s\n", variable, shellQuote(key))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(file)
		return err
	}
	p, err := os.OpenFile(profile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Remove(file)
		return err
	}
	// The variable name is generated from a validated discovery name.
	_, err = fmt.Fprintf(p, "\n. \"$HOME/.config/llama-trunk/%s.env\"\n", variable)
	if closeErr := p.Close(); err == nil {
		err = closeErr
	}
	return err
}
