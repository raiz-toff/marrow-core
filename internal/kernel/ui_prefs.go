package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5"
)

const maxPrincipalUIPrefsBytes = 16384

// GetPrincipalUIPrefs returns stored UI preferences JSON for principalID, or "{}" when absent.
func (s *PGStore) GetPrincipalUIPrefs(ctx context.Context, principalID string) ([]byte, error) {
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return nil, newCE("INVALID_REQUEST", "principal_ui_prefs", 0, "", "", "principal_id is required.", "Provide a non-empty principal_id.")
	}
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT prefs_json::text FROM principal_ui_prefs WHERE principal_id = $1`, pid).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return []byte("{}"), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read principal_ui_prefs for %q: %w", pid, err)
	}
	return raw, nil
}

// PutPrincipalUIPrefs validates and upserts a <=16 KiB JSON object for principalID.
func (s *PGStore) PutPrincipalUIPrefs(ctx context.Context, principalID string, prefsJSON []byte) error {
	pid := strings.TrimSpace(principalID)
	if pid == "" {
		return newCE("INVALID_REQUEST", "principal_ui_prefs", 0, "", "", "principal_id is required.", "Provide a non-empty principal_id.")
	}
	if len(prefsJSON) > maxPrincipalUIPrefsBytes {
		return newCE("PREFS_TOO_LARGE", "principal_ui_prefs", 0, "", "", fmt.Sprintf("UI preferences size %d exceeds %d bytes.", len(prefsJSON), maxPrincipalUIPrefsBytes), "Reduce UI preference payload to 16 KiB or less.")
	}
	if err := validateJSONObjectBytes(prefsJSON); err != nil {
		return newCE("INVALID_REQUEST", "principal_ui_prefs", 0, "", "", fmt.Sprintf("Invalid UI preferences JSON: %v", err), "Provide a valid JSON object.")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO principal_ui_prefs (principal_id, prefs_json, updated_at)
		VALUES ($1, $2::jsonb, now())
		ON CONFLICT (principal_id) DO UPDATE
		SET prefs_json = EXCLUDED.prefs_json,
		    updated_at = now()`,
		pid, string(prefsJSON),
	)
	if err != nil {
		return fmt.Errorf("upsert principal_ui_prefs for %q: %w", pid, err)
	}
	return nil
}

func validateJSONObjectBytes(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("payload is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return err
	}
	if obj == nil {
		return errors.New("JSON value must be an object")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("trailing data after JSON object")
	}
	return nil
}
