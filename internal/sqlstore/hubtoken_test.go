package sqlstore_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func TestHubToken(t *testing.T) {
	sqlstoretest.Run(t, testHubToken)
}

func testHubToken(t *testing.T, kind sqlstoretest.Kind) {
	const first, second = "first-token-0123456789", "second-token-0123456789"
	ctx := t.Context()
	open := kind.New(t)
	db := open(t)
	if err := sqlstore.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	tokens := sqlstore.NewHubToken(db)
	accepts := func(token string) bool {
		t.Helper()
		_, err := tokens.Verify(ctx, token)
		if err != nil && !errors.Is(err, hub.ErrUnauthorized) {
			t.Fatal(err)
		}
		return err == nil
	}
	status := func() (bool, bool) {
		t.Helper()
		set, mustChange, err := tokens.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return set, mustChange
	}

	if set, mustChange := status(); set || mustChange {
		t.Errorf("a new hub: Status() = %v, %v; want false, false", set, mustChange)
	}
	if accepts(first) || accepts("") {
		t.Error("a hub without a token accepted a token")
	}
	if err := tokens.Replace(ctx, first, false); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Replace() without a token: error = %v, want ErrNotFound", err)
	}

	if err := tokens.SetFirst(ctx, first, true); err != nil {
		t.Fatal(err)
	}
	if set, mustChange := status(); !set || !mustChange {
		t.Errorf("after SetFirst with the mark: Status() = %v, %v; want true, true", set, mustChange)
	}
	if mustChange, err := tokens.Verify(ctx, first); err != nil || !mustChange {
		t.Errorf("Verify() of a marked token = %v, %v; want true, nil", mustChange, err)
	}
	if err := tokens.SetFirst(ctx, second, false); !errors.Is(err, hub.ErrAlreadyExists) {
		t.Errorf("a second SetFirst: error = %v, want ErrAlreadyExists", err)
	}
	if set, mustChange := status(); !set || !mustChange {
		t.Errorf("a refused SetFirst changed the mark: Status() = %v, %v", set, mustChange)
	}
	if !accepts(first) || accepts(second) || accepts("") {
		t.Error("after SetFirst the hub must accept the first token only")
	}

	if err := tokens.Replace(ctx, second, false); err != nil {
		t.Fatal(err)
	}
	if accepts(first) || !accepts(second) {
		t.Error("after Replace the hub must accept the second token only")
	}
	if _, mustChange := status(); mustChange {
		t.Error("Replace() without the mark kept the mark")
	}
	if err := tokens.Replace(ctx, second, true); err != nil {
		t.Fatal(err)
	}
	if _, mustChange := status(); !mustChange {
		t.Error("Replace() with the mark did not set it")
	}

	if err := tokens.Reset(ctx, first, false); err != nil {
		t.Fatal(err)
	}
	if !accepts(first) || accepts(second) {
		t.Error("after Reset the hub must accept the reset token only")
	}
	if _, mustChange := status(); mustChange {
		t.Error("Reset() without the mark kept the mark")
	}
	if err := tokens.Reset(ctx, second, true); err != nil {
		t.Fatal(err)
	}
	if _, mustChange := status(); !mustChange {
		t.Error("Reset() with the mark did not set it")
	}

	// Another hub process on the same database knows the token, and the table holds no token.
	if mustChange, err := sqlstore.NewHubToken(open(t)).Verify(ctx, second); err != nil || !mustChange {
		t.Errorf("another process: Verify() = %v, %v; want true, nil", mustChange, err)
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name = 'hubTokenHash'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, second) || len(stored) != 64 {
		t.Errorf("the settings table holds a value of %d characters, want a SHA-256 hash and not the token", len(stored))
	}
}

// An operator who lost the token resets it on a hub that may also have none.
func TestHubTokenResetWithoutToken(t *testing.T) {
	sqlstoretest.Run(t, func(t *testing.T, kind sqlstoretest.Kind) {
		db := kind.New(t)(t)
		if err := sqlstore.Migrate(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		tokens := sqlstore.NewHubToken(db)
		if err := tokens.Reset(t.Context(), "reset-token-0123456789", false); err != nil {
			t.Fatal(err)
		}
		if _, err := tokens.Verify(t.Context(), "reset-token-0123456789"); err != nil {
			t.Errorf("Verify() after Reset on a hub without a token: %v", err)
		}
	})
}
