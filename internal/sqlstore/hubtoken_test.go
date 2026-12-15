package sqlstore

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

func TestHubToken(t *testing.T) {
	const first, second = "first-token-0123456789", "second-token-0123456789"
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hub.db")
	db, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := NewHubToken(db)
	accepts := func(token string) bool {
		t.Helper()
		err := tokens.Verify(ctx, token)
		if err != nil && !errors.Is(err, hub.ErrUnauthorized) {
			t.Fatal(err)
		}
		return err == nil
	}

	if set, err := tokens.IsSet(ctx); err != nil || set {
		t.Errorf("a new hub: IsSet() = %v, %v; want false", set, err)
	}
	if accepts(first) || accepts("") {
		t.Error("a hub without a token accepted a token")
	}
	if err := tokens.Replace(ctx, first); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Replace() without a token: error = %v, want ErrNotFound", err)
	}

	if err := tokens.SetFirst(ctx, first); err != nil {
		t.Fatal(err)
	}
	if set, err := tokens.IsSet(ctx); err != nil || !set {
		t.Errorf("after SetFirst: IsSet() = %v, %v; want true", set, err)
	}
	if err := tokens.SetFirst(ctx, second); !errors.Is(err, hub.ErrAlreadyExists) {
		t.Errorf("a second SetFirst: error = %v, want ErrAlreadyExists", err)
	}
	if !accepts(first) || accepts(second) || accepts("") {
		t.Error("after SetFirst the hub must accept the first token only")
	}

	if err := tokens.Replace(ctx, second); err != nil {
		t.Fatal(err)
	}
	if accepts(first) || !accepts(second) {
		t.Error("after Replace the hub must accept the second token only")
	}

	// Another hub process on the same database knows the token, and the table holds no token.
	other, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	if err := NewHubToken(other).Verify(ctx, second); err != nil {
		t.Errorf("another process: Verify() = %v, want nil", err)
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = ?`, hubTokenSetting).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, second) || len(stored) != 64 {
		t.Errorf("the settings table holds a value of %d characters, want a SHA-256 hash and not the token", len(stored))
	}
}
