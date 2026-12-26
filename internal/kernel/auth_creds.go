package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AuthCredentialRecord represents one row in auth_credentials.
type AuthCredentialRecord struct {
	CredentialID    string
	PrincipalID     string
	AdapterKind     string
	PublicKeyOrHash []byte
	Metadata        map[string]any
	DisabledAt      *time.Time
	CreatedAt       time.Time
}

// UpsertAuthCredential inserts or updates one auth_credentials record.
func (s *PGStore) UpsertAuthCredential(ctx context.Context, rec AuthCredentialRecord) error {
	credID := strings.TrimSpace(rec.CredentialID)
	pid := strings.TrimSpace(rec.PrincipalID)
	adapter := strings.TrimSpace(rec.AdapterKind)
	if credID == "" || pid == "" || adapter == "" {
		return errors.New("credential_id, principal_id, and adapter_kind are required")
	}
	if len(rec.PublicKeyOrHash) == 0 {
		return errors.New("public_key_or_hash must not be empty")
	}
	metaRaw := []byte("{}")
	var err error
	if rec.Metadata != nil {
		metaRaw, err = json.Marshal(rec.Metadata)
		if err != nil {
			return fmt.Errorf("marshal credential metadata: %w", err)
		}
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO auth_credentials (credential_id, principal_id, adapter_kind, public_key_or_hash, metadata_json, disabled_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6)
		ON CONFLICT (credential_id) DO UPDATE
		SET principal_id       = EXCLUDED.principal_id,
		    adapter_kind       = EXCLUDED.adapter_kind,
		    public_key_or_hash = EXCLUDED.public_key_or_hash,
		    metadata_json      = EXCLUDED.metadata_json,
		    disabled_at        = EXCLUDED.disabled_at`,
		credID, pid, adapter, rec.PublicKeyOrHash, metaRaw, rec.DisabledAt,
	)
	return err
}

// ListAuthCredentials returns active and disabled credentials matching optional filters.
func (s *PGStore) ListAuthCredentials(ctx context.Context, principalID, adapterKind string) ([]AuthCredentialRecord, error) {
	pid := strings.TrimSpace(principalID)
	adapter := strings.TrimSpace(adapterKind)
	rows, err := s.pool.Query(ctx, `
		SELECT credential_id, principal_id, adapter_kind, public_key_or_hash, metadata_json::text, disabled_at, created_at
		FROM auth_credentials
		WHERE ($1 = '' OR principal_id = $1)
		  AND ($2 = '' OR adapter_kind = $2)
		ORDER BY created_at ASC, credential_id ASC`, pid, adapter)
	if err != nil {
		return nil, fmt.Errorf("list auth_credentials: %w", err)
	}
	defer rows.Close()

	out := make([]AuthCredentialRecord, 0)
	for rows.Next() {
		var rec AuthCredentialRecord
		var metaText string
		if err := rows.Scan(&rec.CredentialID, &rec.PrincipalID, &rec.AdapterKind, &rec.PublicKeyOrHash, &metaText, &rec.DisabledAt, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan auth_credentials row: %w", err)
		}
		if len(metaText) > 0 {
			_ = json.Unmarshal([]byte(metaText), &rec.Metadata)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DisableAuthCredential marks one auth_credentials row disabled idempotently.
func (s *PGStore) DisableAuthCredential(ctx context.Context, credentialID string) error {
	credID := strings.TrimSpace(credentialID)
	if credID == "" {
		return errors.New("credential_id is required")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth_credentials
		SET disabled_at = COALESCE(disabled_at, now())
		WHERE credential_id = $1`, credID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("auth credential %q not found: %w", credID, pgx.ErrNoRows)
	}
	return nil
}

// GetNamespace4Eyes returns enforce_4eyes_on_admins for a namespace UUID or name.
// It returns false, nil when the namespace row is absent.
func (s *PGStore) GetNamespace4Eyes(ctx context.Context, namespaceID string) (bool, error) {
	ns := strings.TrimSpace(namespaceID)
	if ns == "" {
		return false, nil
	}
	var enforce bool
	var err error
	if validateUUIDs(ns) == nil {
		err = s.pool.QueryRow(ctx, `SELECT enforce_4eyes_on_admins FROM namespaces WHERE namespace_id = $1::uuid`, ns).Scan(&enforce)
	} else {
		err = s.pool.QueryRow(ctx, `SELECT enforce_4eyes_on_admins FROM namespaces WHERE name = $1`, ns).Scan(&enforce)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return enforce, err
}
