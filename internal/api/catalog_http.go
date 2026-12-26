package api

import (
	"net/http"
	"os"
	"strings"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func (s *Server) handleExtensionsCatalog(w http.ResponseWriter, r *http.Request) {
	cap := capFromCtx(r.Context())
	if !s.mustAllowOp(w, cap, "read", "ui.bootstrap", "manage_extensions") {
		return
	}
	path := strings.TrimSpace(s.catalogPath)
	if path == "" {
		s.writeJSON(w, http.StatusOK, map[string]any{"catalog_id": "", "entries": []schema.CatalogEntry{}})
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		s.errJSON(w, http.StatusServiceUnavailable, "CATALOG_UNAVAILABLE", "Catalog index could not be read.", "Check --catalog path.")
		return
	}
	idx, diags := schema.LoadCatalogIndex(raw, schema.LintOptions{})
	if len(diags) > 0 {
		s.errJSON(w, http.StatusUnprocessableEntity, diags[0].Code, diags[0].Message, diags[0].FixHint)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	s.writeJSON(w, http.StatusOK, map[string]any{
		"catalog_id":   idx.CatalogID,
		"generated_at": idx.GeneratedAt,
		"entries":      schema.SearchCatalog(idx, q, kind),
	})
}
