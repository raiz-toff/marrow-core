package kernel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const namespaceCols = `namespace_id::text, name, description, enforce_4eyes_on_admins, archived_at, created_at`

// NamespaceRecord represents one row in namespaces.
type NamespaceRecord struct {
	NamespaceID          string
	Name                 string
	Description          string
	Enforce4EyesOnAdmins bool
	ArchivedAt           *time.Time
	CreatedAt            time.Time
}

// ListNamespaces returns namespaces ordered by name.
func (s *PGStore) ListNamespaces(ctx context.Context, includeArchived bool) ([]NamespaceRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+namespaceCols+`
		FROM namespaces
		WHERE ($1 OR archived_at IS NULL)
		ORDER BY name ASC`, includeArchived)
	if err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	defer rows.Close()

	out := make([]NamespaceRecord, 0)
	for rows.Next() {
		rec, sErr := scanNamespaceRow(rows)
		if sErr != nil {
			return nil, fmt.Errorf("scan namespace row: %w", sErr)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// CreateNamespace inserts a new namespace row, generating a UUIDv7 when absent.
func (s *PGStore) CreateNamespace(ctx context.Context, rec NamespaceRecord) (NamespaceRecord, error) {
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		return NamespaceRecord{}, newCE("INVALID_REQUEST", "namespace", 0, "", "", "Namespace name is required.", "Provide a non-empty namespace name.")
	}
	nsID := strings.TrimSpace(rec.NamespaceID)
	if nsID == "" {
		generated, err := newUUIDv7String()
		if err != nil {
			return NamespaceRecord{}, fmt.Errorf("generate namespace_id: %w", err)
		}
		nsID = generated
	} else if err := validateUUIDs(nsID); err != nil {
		return NamespaceRecord{}, newCE("INVALID_REQUEST", "namespace", 0, "", "", err.Error(), "Provide a canonical UUID or omit namespace_id.")
	}
	desc := strings.TrimSpace(rec.Description)

	created, err := scanNamespaceRow(s.pool.QueryRow(ctx, `
		INSERT INTO namespaces (namespace_id, name, description, enforce_4eyes_on_admins, archived_at)
		VALUES ($1::uuid, $2, $3, $4, $5)
		RETURNING `+namespaceCols,
		nsID, name, nullString(desc), rec.Enforce4EyesOnAdmins, rec.ArchivedAt,
	))
	if IsSQLState(err, "23505") {
		return NamespaceRecord{}, newCE("NAMESPACE_EXISTS", "namespace", 0, "", "", fmt.Sprintf("Namespace %q or ID %q already exists.", name, nsID), "Choose a unique namespace name and ID.")
	}
	if err != nil {
		return NamespaceRecord{}, fmt.Errorf("create namespace %q: %w", name, err)
	}
	return created, nil
}

// UpdateNamespace updates mutable fields on a namespace by UUID or name.
// It rejects attempts to archive the default namespace.
func (s *PGStore) UpdateNamespace(ctx context.Context, idOrName string, description *string, enforce4Eyes *bool, archived *bool) (NamespaceRecord, error) {
	key := strings.TrimSpace(idOrName)
	if key == "" {
		return NamespaceRecord{}, newCE("INVALID_REQUEST", "namespace", 0, "", "", "Namespace ID or name is required.", "Provide a namespace UUID or name.")
	}

	var existing NamespaceRecord
	var err error
	if validateUUIDs(key) == nil {
		existing, err = scanNamespaceRow(s.pool.QueryRow(ctx, `SELECT `+namespaceCols+` FROM namespaces WHERE namespace_id = $1::uuid`, key))
	} else {
		existing, err = scanNamespaceRow(s.pool.QueryRow(ctx, `SELECT `+namespaceCols+` FROM namespaces WHERE name = $1`, key))
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return NamespaceRecord{}, fmt.Errorf("namespace %q not found: %w", key, pgx.ErrNoRows)
	}
	if err != nil {
		return NamespaceRecord{}, fmt.Errorf("load namespace %q: %w", key, err)
	}

	if archived != nil && *archived && existing.NamespaceID == defaultNamespaceID {
		return NamespaceRecord{}, newCE("DEFAULT_NAMESPACE_PROTECTED", "namespace", 0, "", "", "The default namespace cannot be archived.", "Archive a non-default namespace instead.")
	}

	setDesc := description != nil
	var descVal *string
	if description != nil {
		descVal = nullString(strings.TrimSpace(*description))
	}
	setEnforce := enforce4Eyes != nil
	enforceVal := existing.Enforce4EyesOnAdmins
	if enforce4Eyes != nil {
		enforceVal = *enforce4Eyes
	}
	setArchived := archived != nil
	archivedVal := false
	if archived != nil {
		archivedVal = *archived
	}

	updated, err := scanNamespaceRow(s.pool.QueryRow(ctx, `
		UPDATE namespaces
		SET description             = CASE WHEN $2 THEN $3 ELSE description END,
		    enforce_4eyes_on_admins = CASE WHEN $4 THEN $5 ELSE enforce_4eyes_on_admins END,
		    archived_at             = CASE WHEN $6 THEN (CASE WHEN $7 THEN COALESCE(archived_at, now()) ELSE NULL END) ELSE archived_at END
		WHERE namespace_id = $1::uuid
		RETURNING `+namespaceCols,
		existing.NamespaceID, setDesc, descVal, setEnforce, enforceVal, setArchived, archivedVal,
	))
	if err != nil {
		return NamespaceRecord{}, fmt.Errorf("update namespace %q: %w", existing.NamespaceID, err)
	}
	return updated, nil
}

func scanNamespaceRow(row pgx.Row) (NamespaceRecord, error) {
	var rec NamespaceRecord
	var descPtr *string
	if err := row.Scan(&rec.NamespaceID, &rec.Name, &descPtr, &rec.Enforce4EyesOnAdmins, &rec.ArchivedAt, &rec.CreatedAt); err != nil {
		return NamespaceRecord{}, err
	}
	rec.Description = derefStr(descPtr)
	return rec, nil
}
