package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlite"
)

// resetTokenHub writes the config files of a SQLite hub whose token is old, and
// returns their flags and a function that tells whether the hub takes a token.
func resetTokenHub(t *testing.T, old string) ([]string, func(string) bool) {
	t.Helper()
	dir := t.TempDir()
	databasePath := filepath.Join(dir, "hub.db")
	write := func(name string, value any) string {
		path := filepath.Join(dir, name)
		content, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	configPath := write("config.json", map[string]any{
		"databasePath": databasePath,
		"objectStore":  map[string]string{"endpoint": "http://127.0.0.1:1", "bucket": "unused"},
	})
	secretPath := write("secret-config.json", map[string]any{})

	db, err := sqlite.Open(databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	tokens := sqlstore.NewHubToken(db)
	if err := tokens.SetFirst(t.Context(), old, false); err != nil {
		t.Fatal(err)
	}
	takes := func(token string) bool {
		_, err := tokens.Verify(t.Context(), token)
		return err == nil
	}
	return []string{"-config", configPath, "-secret-config", secretPath}, takes
}

func TestResetToken(t *testing.T) {
	const old, reset = "old-token-0123456789", "reset-token-0123456789"

	t.Run("replaces the token with the one on stdin", func(t *testing.T) {
		args, takes := resetTokenHub(t, old)
		var out bytes.Buffer
		if err := resetToken(t.Context(), args, strings.NewReader(reset+"\n"), &out); err != nil {
			t.Fatalf("resetToken: %v\n%s", err, &out)
		}
		if takes(old) || !takes(reset) {
			t.Error("after reset-token the hub must take the new token only")
		}
		if strings.Contains(out.String(), reset) {
			t.Error("reset-token printed the token")
		}
	})

	t.Run("refuses a bad token and keeps the old one", func(t *testing.T) {
		args, takes := resetTokenHub(t, old)
		for _, input := range []string{"", "short", strings.Repeat("a", 200), "has spaces in the token 0123"} {
			if err := resetToken(t.Context(), args, strings.NewReader(input), &bytes.Buffer{}); err == nil {
				t.Errorf("stdin %.20q: no error", input)
			}
		}
		if !takes(old) {
			t.Error("a refused reset changed the token")
		}
	})

	t.Run("refuses the token as an argument", func(t *testing.T) {
		args, takes := resetTokenHub(t, old)
		if err := resetToken(t.Context(), append(args, reset), strings.NewReader(reset), &bytes.Buffer{}); err == nil {
			t.Error("a token in the arguments was taken")
		}
		if !takes(old) {
			t.Error("a refused reset changed the token")
		}
	})
}
