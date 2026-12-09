package sqlstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// CredentialStore keeps a SHA-256 hash of each cluster's access key.
// The keys are random 256-bit values, so a fast hash is enough.
type CredentialStore struct {
	db *sql.DB
}

var _ hub.CredentialStore = (*CredentialStore)(nil)

func NewCredentialStore(db *sql.DB) *CredentialStore {
	return &CredentialStore{db: db}
}

func hashAccessKey(accessKey string) string {
	sum := sha256.Sum256([]byte(accessKey))
	return hex.EncodeToString(sum[:])
}

func (s *CredentialStore) Issue(ctx context.Context, cluster hub.ClusterID) (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	accessKey := hex.EncodeToString(secret)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO credentials (cluster_id, access_key_hash, issued_at) VALUES (?, ?, ?)
		ON CONFLICT (cluster_id) DO UPDATE SET access_key_hash = excluded.access_key_hash, issued_at = excluded.issued_at`,
		string(cluster), hashAccessKey(accessKey), time.Now().UnixMilli())
	if err != nil {
		return "", err
	}
	return accessKey, nil
}

func (s *CredentialStore) Verify(ctx context.Context, cluster hub.ClusterID, accessKey string) error {
	var want string
	err := s.db.QueryRowContext(ctx, `SELECT access_key_hash FROM credentials WHERE cluster_id = ?`, string(cluster)).Scan(&want)
	if errors.Is(err, sql.ErrNoRows) {
		return hub.ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(want), []byte(hashAccessKey(accessKey))) != 1 {
		return hub.ErrUnauthorized
	}
	return nil
}

func (s *CredentialStore) Revoke(ctx context.Context, cluster hub.ClusterID) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM credentials WHERE cluster_id = ?`, string(cluster))
	return err
}
