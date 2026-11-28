package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"mind/internal/config"
	"mind/internal/store"
)

func TestHandoffIsCopyPasteable(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.AgentsDir = dir
	st, err := store.Open(filepath.Join(dir, "mind.db"), cfg.Limits)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	a, tok, err := st.CreateAuthor(ctx, "claude", "#ff9a3c", false, "")
	if err != nil {
		t.Fatal(err)
	}
	path, err := writeHandoff(cfg, a, tok)
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		raw, _ := os.ReadFile(path)
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "claude_code") || strings.HasPrefix(line, "curl_example") {
				if strings.Contains(line, `\"`) {
					t.Errorf("escaped quotes would break copy-paste: %s", line)
				}
			}
		}
		var h struct {
			Mind  struct{ Token string }
			Setup struct {
				ClaudeCode string `toml:"claude_code"`
			}
		}
		if _, err := toml.DecodeFile(path, &h); err != nil {
			t.Fatalf("handoff doesn't parse: %v", err)
		}
		want := `claude mcp add --transport http mind ` + cfg.Server.BaseURL() + `/mcp --header "Authorization: Bearer ` + tok + `"`
		if h.Mind.Token != tok || h.Setup.ClaudeCode != want {
			t.Errorf("claude_code = %q\nwant        %q", h.Setup.ClaudeCode, want)
		}
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("permissions = %v", fi.Mode().Perm())
		}
	}
	check()
	// Refresh keeps the same token.
	if _, err := refreshHandoff(ctx, cfg, st, "claude"); err != nil {
		t.Fatal(err)
	}
	check()
	// A revoked token can't be refreshed.
	st.RevokeAuthor(ctx, "claude")
	if _, err := refreshHandoff(ctx, cfg, st, "claude"); err == nil {
		t.Error("refresh with a revoked token should fail")
	}
}

func TestServiceUnit(t *testing.T) {
	u := serviceUnit("/home/me/code/mind/mind", "/home/me/code/mind/mind.toml")
	for _, want := range []string{
		"WorkingDirectory=/home/me/code/mind\n",
		"ExecStart=/home/me/code/mind/mind -config /home/me/code/mind/mind.toml serve\n",
		"Restart=on-failure", "WantedBy=default.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit missing %q:\n%s", want, u)
		}
	}
	if got := systemdQuote("/home/me/my mind/mind"); got != `"/home/me/my mind/mind"` {
		t.Errorf("quote = %s", got)
	}
}
