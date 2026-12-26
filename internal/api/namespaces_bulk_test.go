package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

type nsBulkStore struct {
	*authTestStore
	namespaces []kernel.NamespaceRecord
	queryPage  kernel.OverlayPage
}

func (s *nsBulkStore) ListNamespaces(_ context.Context, includeArchived bool) ([]kernel.NamespaceRecord, error) {
	var out []kernel.NamespaceRecord
	for _, n := range s.namespaces {
		if includeArchived || n.ArchivedAt == nil {
			out = append(out, n)
		}
	}
	return out, nil
}

func (s *nsBulkStore) CreateNamespace(_ context.Context, rec kernel.NamespaceRecord) (kernel.NamespaceRecord, error) {
	for _, n := range s.namespaces {
		if n.Name == rec.Name {
			return kernel.NamespaceRecord{}, &kernel.ConstraintError{Code: "NAMESPACE_EXISTS", Message: "Namespace already exists."}
		}
	}
	if rec.NamespaceID == "" {
		rec.NamespaceID = newUUIDv7String()
	}
	rec.CreatedAt = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	s.namespaces = append(s.namespaces, rec)
	return rec, nil
}

func (s *nsBulkStore) UpdateNamespace(_ context.Context, idOrName string, desc *string, enf *bool, arch *bool) (kernel.NamespaceRecord, error) {
	for i := range s.namespaces {
		if s.namespaces[i].NamespaceID == idOrName || s.namespaces[i].Name == idOrName {
			if arch != nil && *arch && s.namespaces[i].NamespaceID == defaultNamespaceID {
				return kernel.NamespaceRecord{}, &kernel.ConstraintError{Code: "DEFAULT_NAMESPACE_PROTECTED", Message: "Default namespace cannot be archived."}
			}
			if desc != nil {
				s.namespaces[i].Description = *desc
			}
			if enf != nil {
				s.namespaces[i].Enforce4EyesOnAdmins = *enf
			}
			if arch != nil {
				if *arch {
					now := time.Date(2026, 12, 25, 12, 5, 0, 0, time.UTC)
					s.namespaces[i].ArchivedAt = &now
				} else {
					s.namespaces[i].ArchivedAt = nil
				}
			}
			return s.namespaces[i], nil
		}
	}
	return kernel.NamespaceRecord{}, errors.New("no rows in result set")
}

func (s *nsBulkStore) QueryOverlay(_ context.Context, _ kernel.OverlayQuery) (kernel.OverlayPage, error) {
	return s.queryPage, nil
}

func newNSBulkServer(t *testing.T) (*Server, *nsBulkStore, func(auth.Capability) string) {
	t.Helper()
	baseSrv, baseStore, priv := newAuthTestServer(t, standardACLYAML, true)
	store := &nsBulkStore{
		authTestStore: baseStore,
		namespaces: []kernel.NamespaceRecord{
			{NamespaceID: defaultNamespaceID, Name: "default", CreatedAt: time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
			{NamespaceID: "00000000-0000-7000-8000-000000000099", Name: "prod", CreatedAt: time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)},
		},
		queryPage: kernel.OverlayPage{
			SnapshotID: "0@1",
			Items: []kernel.EntityView{
				{
					BranchID:    0,
					SnapshotSeq: 1,
					NamespaceID: defaultNamespaceID,
					KindID:      "sec.core.Contact",
					EntityID:    "00000000-0000-7000-8000-000000000001",
					Intended: map[string]any{
						"name":  "Alice",
						"email": "alice@example.com",
						"code":  "CONF-SECRET",
						"token": "vault://prod/api/token",
					},
				},
			},
		},
	}
	srv, err := NewServer(Config{
		Store:              store,
		Verifier:           baseSrv.verifier,
		ACLStore:           baseSrv.aclStore,
		SigningKey:         priv,
		SigningKID:         "k1",
		SecretFields:       map[string][]string{"sec.core.Contact": {"token"}},
		FieldSensitivities: map[string]map[string]string{"sec.core.Contact": {"email": "pii", "code": "confidential"}},
		Now:                baseSrv.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	mint := func(c auth.Capability) string {
		if c.CapVersion == "" {
			c.CapVersion = "1"
		}
		if c.IssuedAt.IsZero() {
			c.IssuedAt = baseSrv.now().Add(-time.Second)
		}
		if c.ExpiresAt.IsZero() {
			c.ExpiresAt = baseSrv.now().Add(30 * time.Minute)
		}
		tok, err := signCapToken(priv, "k1", c)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	return srv, store, mint
}

func TestNamespacesHTTP_CRUDAndAudit(t *testing.T) {
	srv, store, mint := newNSBulkServer(t)
	adminTok := mint(auth.Capability{
		PrincipalID: "usr_admin", PrincipalType: "human",
		AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"*"},
	})
	scopedTok := mint(auth.Capability{
		PrincipalID: "usr_alice", PrincipalType: "human",
		AllowedNamespaces: []string{defaultNamespaceID}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"read"},
	})

	// Non-admin sees only allowed namespace; cannot create.
	rList := doJSONReq(srv, http.MethodGet, "/v1/namespaces", scopedTok, nil)
	if rList.Code != 200 || strings.Contains(rList.Body.String(), `"prod"`) || !strings.Contains(rList.Body.String(), `"default"`) {
		t.Fatalf("scoped list namespaces unexpected: status=%d body=%s", rList.Code, rList.Body.String())
	}
	if rDeny := doJSONReq(srv, http.MethodPost, "/v1/namespaces", scopedTok, map[string]any{"name": "staging"}); rDeny.Code != 403 {
		t.Fatalf("non-admin create namespace status=%d want=403", rDeny.Code)
	}

	// Admin creates, rejects duplicate (409), updates, rejects default archive (400).
	rCreate := doJSONReq(srv, http.MethodPost, "/v1/namespaces", adminTok, map[string]any{"name": "staging", "description": "stage env", "enforce_4eyes_on_admins": true})
	if rCreate.Code != 201 {
		t.Fatalf("admin create namespace status=%d body=%s", rCreate.Code, rCreate.Body.String())
	}
	if rDup := doJSONReq(srv, http.MethodPost, "/v1/namespaces", adminTok, map[string]any{"name": "staging"}); rDup.Code != 409 {
		t.Fatalf("duplicate namespace status=%d want=409", rDup.Code)
	}
	if rPatch := doJSONReq(srv, http.MethodPatch, "/v1/namespaces/staging", adminTok, map[string]any{"archived": true}); rPatch.Code != 200 || !strings.Contains(rPatch.Body.String(), `"archived_at"`) {
		t.Fatalf("archive staging status=%d body=%s", rPatch.Code, rPatch.Body.String())
	}
	if rDef := doJSONReq(srv, http.MethodPatch, "/v1/namespaces/"+defaultNamespaceID, adminTok, map[string]any{"archived": true}); rDef.Code != 400 || !strings.Contains(rDef.Body.String(), "DEFAULT_NAMESPACE_PROTECTED") {
		t.Fatalf("archive default status=%d body=%s", rDef.Code, rDef.Body.String())
	}
	if !store.hasAudit("namespace_created") || !store.hasAudit("namespace_updated") {
		t.Fatalf("missing namespace audit entries: %+v", store.auditEntries)
	}
}

func TestBulkImportExport_MainGuardAndRedaction(t *testing.T) {
	srv, store, mint := newNSBulkServer(t)
	tok := mint(auth.Capability{
		PrincipalID: "usr_alice", PrincipalType: "human",
		AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended", "observed"}, AllowedOperations: []string{"read", "write", "commit"},
		SchemaScopes: []auth.SchemaScope{{Kind: "*"}},
	})

	// Direct import to main without create_branch_name MUST return 403 DIRECT_MAIN_WRITE_FORBIDDEN.
	rMain := doJSONReq(srv, http.MethodPost, "/v1/branches/0/import", tok, map[string]any{
		"format": "ndjson", "kind": "sec.core.Contact",
		"payload": `{"name":"Alice","email":"a@b.com"}`,
	})
	if rMain.Code != 403 || !strings.Contains(rMain.Body.String(), "DIRECT_MAIN_WRITE_FORBIDDEN") {
		t.Fatalf("direct main import status=%d body=%s", rMain.Code, rMain.Body.String())
	}

	// Import with create_branch_name opens a new branch and skips plaintext secret_ref row.
	rImp := doJSONReq(srv, http.MethodPost, "/v1/branches/0/import", tok, map[string]any{
		"format": "ndjson", "kind": "sec.core.Contact", "create_branch_name": "b/import-test",
		"payload": "{\"name\":\"Ok\",\"token\":\"vault://a/b\"}\n{\"name\":\"Bad\",\"token\":\"plaintext-secret\"}\n",
	})
	if rImp.Code != 200 {
		t.Fatalf("branch import status=%d body=%s", rImp.Code, rImp.Body.String())
	}
	var impResp map[string]any
	if err := json.Unmarshal(rImp.Body.Bytes(), &impResp); err != nil {
		t.Fatal(err)
	}
	if impResp["staged_count"].(float64) != 1 || impResp["skipped_count"].(float64) != 1 || impResp["branch_id"].(float64) == 0 {
		t.Fatalf("unexpected import response: %s", rImp.Body.String())
	}

	// Export redacts pii, confidential, and secret_ref for unauthorized callers in YAML, NDJSON, and CSV.
	for _, f := range []string{"yaml", "ndjson", "csv"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/branches/0/export?kind=sec.core.Contact&format="+f, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("export %s status=%d body=%s", f, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if strings.Contains(body, "alice@example.com") || strings.Contains(body, "CONF-SECRET") || strings.Contains(body, "prod/api") {
			t.Fatalf("export %s leaked sensitive/secret data: %s", f, body)
		}
		if !strings.Contains(body, redactedPII) || !strings.Contains(body, redactedConfidential) {
			t.Fatalf("export %s missing redaction placeholders: %s", f, body)
		}
	}
	if !store.hasAudit("data_imported") || !store.hasAudit("data_exported") {
		t.Fatalf("missing bulk data audit entries: %+v", store.auditEntries)
	}

	// Break-glass and revoke audit detail check (S2 follow-up).
	adminTok := mint(auth.Capability{
		PrincipalID: "usr_admin", PrincipalType: "human",
		AllowedNamespaces: []string{"*"}, AllowedBranches: []string{"*"},
		AllowedPlanes: []string{"intended"}, AllowedOperations: []string{"*"},
	})
	_ = doJSONReq(srv, http.MethodPost, "/v1/auth/revoke", adminTok, map[string]any{"principal_id": "usr_bob", "reason": "compromised_laptop"})
	store.ns4Eyes[defaultNamespaceID] = true
	store.proposals["prop_bg"] = kernel.ProposalRecord{ProposalID: "prop_bg", BranchID: 7, PrincipalID: "usr_admin", PrincipalType: "human", Status: "open"}
	_ = doJSONReq(srv, http.MethodPost, "/v1/branches/7/merge", adminTok, map[string]any{"target_branch_id": 0, "proposal_id": "prop_bg", "break_glass": true, "break_glass_rationale": "SEV1-cutover"})
	var gotRevokeDetail, gotBGDetail bool
	for _, e := range store.auditEntries {
		if e.EventKind == "auth.revoke" && e.Detail["target"] == "usr_bob" && e.Detail["reason"] == "compromised_laptop" {
			gotRevokeDetail = true
		}
		if e.EventKind == "proposal_break_glass_override" && e.Detail["rationale"] == "SEV1-cutover" {
			gotBGDetail = true
		}
	}
	if !gotRevokeDetail || !gotBGDetail {
		t.Fatalf("missing S2 audit detail polish: revoke=%v bg=%v entries=%+v", gotRevokeDetail, gotBGDetail, store.auditEntries)
	}

	// ParseBulkPayload CSV requires kind.
	if _, err := parseBulkPayload("csv", "a,b\n1,2\n", ""); err == nil {
		t.Fatal("expected csv import without kind to fail")
	}
	var _ bytes.Buffer
}
