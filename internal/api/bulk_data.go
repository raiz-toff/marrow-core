package api

import (
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/ownership"
	"go.yaml.in/yaml/v3"
)

const (
	maxBulkImportBytes   int64 = 4 << 20
	maxBulkImportRecords       = 500
	maxBulkExportRecords       = 5000
)

type (
	bulkImportRequest struct {
		Format           string `json:"format"`
		Kind             string `json:"kind,omitempty"`
		NamespaceID      string `json:"namespace_id,omitempty"`
		CreateBranchName string `json:"create_branch_name,omitempty"`
		Payload          string `json:"payload"`
	}
	bulkImportError struct {
		Index   int    `json:"index"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
)

func (s *Server) handleBranchImport(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok {
		return
	}
	if !s.mustAllowOp(w, cap, "write", "commit", "import") {
		return
	}
	var req bulkImportRequest
	if _, ok := s.readStrictJSON(w, r, maxBulkImportBytes, &req); !ok {
		return
	}
	createName := strings.TrimSpace(req.CreateBranchName)
	if id == 0 && createName == "" {
		s.errJSON(w, http.StatusForbidden, "DIRECT_MAIN_WRITE_FORBIDDEN", "Direct imports to main are forbidden.", "Set create_branch_name or import into a branch id > 0.")
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "yaml" && format != "ndjson" && format != "csv" {
		s.badReq(w, fmt.Sprintf("Unsupported import format %q.", req.Format), "Use yaml, ndjson, or csv.")
		return
	}
	if int64(len(req.Payload)) > maxBulkImportBytes {
		s.errJSON(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Import payload exceeds 4 MiB limit.", "Split the import into smaller batches.")
		return
	}
	defaultNS := cmpOr(strings.TrimSpace(req.NamespaceID), defaultNamespaceID)
	if _, ok := s.mustAllowNamespace(w, cap, defaultNS); !ok {
		return
	}
	rows, err := parseBulkPayload(format, req.Payload, strings.TrimSpace(req.Kind))
	if err != nil {
		s.badReq(w, "Import payload parse failed.", redactLogString(err.Error()))
		return
	}
	if len(rows) > maxBulkImportRecords {
		s.errJSON(w, http.StatusBadRequest, "IMPORT_LIMIT_EXCEEDED", fmt.Sprintf("Import contains %d records; max is %d.", len(rows), maxBulkImportRecords), "Split into batches of at most 500 records.")
		return
	}
	if !s.allowMutationRate(w, cap, len(rows)) {
		return
	}

	muts, rowErrs := s.normalizeBulkRows(rows, strings.TrimSpace(req.Kind), defaultNS, cap)
	var branch kernel.BranchRecord
	if createName != "" {
		if !cap.AllowsBranch(createName, -1) {
			s.errJSON(w, http.StatusForbidden, "BRANCH_FORBIDDEN", "Capability denies creating target branch.", "Request a capability covering the new branch.")
			return
		}
		branch, err = s.store.CreateBranch(r.Context(), kernel.BranchSpec{BranchID: randomBranchID(), Name: createName})
		if !s.ok(w, err, "Create import branch failed.") {
			return
		}
	} else {
		if branch, ok = s.mustAllowBranch(w, r.Context(), cap, id); !ok {
			return
		}
		if branch.Status != "open" {
			s.errJSON(w, http.StatusConflict, "BRANCH_NOT_OPEN", "Target branch is not open.", "Open a new branch for import.")
			return
		}
	}

	snapID := fmt.Sprintf("%d@%d", branch.BranchID, branch.LastSnapshotSeq)
	if len(muts) > 0 {
		rcpts, ok := s.commitChecked(w, r.Context(), cap, branch, muts)
		if !ok {
			return
		}
		if len(rcpts) > 0 {
			snapID = rcpts[len(rcpts)-1].SnapshotID
		}
	}
	s.recordSecurityAuditDetail(r.Context(), "data_imported", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{
		"branch_id":     branch.BranchID,
		"namespace_id":  defaultNS,
		"format":        format,
		"staged_count":  len(muts),
		"skipped_count": len(rowErrs),
	})
	s.writeJSON(w, http.StatusOK, map[string]any{
		"branch_id":     branch.BranchID,
		"branch_name":   branch.Name,
		"snapshot_id":   snapID,
		"staged_count":  len(muts),
		"skipped_count": len(rowErrs),
		"errors":        rowErrs,
	})
}

func (s *Server) normalizeBulkRows(rows []map[string]any, defaultKind, defaultNS string, cap auth.Capability) ([]kernel.EntityMutation, []bulkImportError) {
	muts := make([]kernel.EntityMutation, 0, len(rows))
	errs := make([]bulkImportError, 0)
	for i, row := range rows {
		kindID := cmpOr(strings.TrimSpace(scalarString(row["kind_id"])), defaultKind)
		if kindID == "" {
			errs = append(errs, bulkImportError{Index: i, Code: "MISSING_KIND", Message: "Record requires kind_id or top-level kind."})
			continue
		}
		ns := cmpOr(strings.TrimSpace(scalarString(row["namespace_id"])), defaultNS)
		if !cap.AllowsNamespace(ns) {
			errs = append(errs, bulkImportError{Index: i, Code: "NAMESPACE_FORBIDDEN", Message: "Capability denies target namespace."})
			continue
		}
		plane := cmpOr(strings.TrimSpace(scalarString(row["plane"])), "intended")
		if plane != "intended" && plane != "observed" {
			errs = append(errs, bulkImportError{Index: i, Code: "INVALID_PLANE", Message: fmt.Sprintf("Invalid plane %q.", plane)})
			continue
		}
		if !cap.AllowsPlane(plane) {
			errs = append(errs, bulkImportError{Index: i, Code: "PLANE_FORBIDDEN", Message: fmt.Sprintf("Capability denies plane %q.", plane)})
			continue
		}
		op := cmpOr(strings.TrimSpace(scalarString(row["op"])), "upsert")
		eid := cmpOr(strings.TrimSpace(scalarString(row["entity_id"])), newUUIDv7String())
		fields, ok := extractRowFields(row)
		if !ok {
			errs = append(errs, bulkImportError{Index: i, Code: "INVALID_FIELDS", Message: "fields must be an object."})
			continue
		}
		if badField := findInvalidSecretField(kindID, fields, s.secretFields); badField != "" {
			errs = append(errs, bulkImportError{Index: i, Code: "INVALID_SECRET_REF", Message: fmt.Sprintf("Field %q must use a valid secret_ref URI.", badField)})
			continue
		}
		muts = append(muts, kernel.EntityMutation{Op: op, NamespaceID: ns, KindID: kindID, EntityID: eid, Plane: plane, Fields: fields})
	}
	return muts, errs
}

func extractRowFields(row map[string]any) (map[string]any, bool) {
	if raw, has := row["fields"]; has {
		m, ok := raw.(map[string]any)
		return m, ok
	}
	if raw, has := row["intended"]; has {
		if m, ok := raw.(map[string]any); ok {
			return m, true
		}
		return nil, false
	}
	out := make(map[string]any, len(row))
	for k, v := range row {
		if k == "kind_id" || k == "entity_id" || k == "namespace_id" || k == "plane" || k == "op" {
			continue
		}
		out[k] = v
	}
	return out, true
}

func findInvalidSecretField(kindID string, fields map[string]any, secrets map[string][]string) string {
	for _, fn := range secrets[kindID] {
		val, ok := fields[fn]
		if !ok || val == nil {
			continue
		}
		str, isStr := val.(string)
		if !isStr {
			return fn
		}
		low := strings.ToLower(strings.TrimSpace(str))
		if low != "" && !strings.HasPrefix(low, "vault://") && !strings.HasPrefix(low, "env://") && !strings.HasPrefix(low, "sops://") && !strings.HasPrefix(low, "k8s-secret://") {
			return fn
		}
	}
	return ""
}

func parseBulkPayload(format, payload, defaultKind string) ([]map[string]any, error) {
	if strings.TrimSpace(payload) == "" {
		return nil, errors.New("payload must not be empty")
	}
	switch format {
	case "ndjson":
		var out []map[string]any
		for i, line := range strings.Split(payload, "\n") {
			t := strings.TrimSpace(line)
			if t == "" {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(t), &obj); err != nil || obj == nil {
				return nil, fmt.Errorf("ndjson line %d must be a JSON object", i+1)
			}
			out = append(out, obj)
		}
		return out, nil
	case "yaml":
		dec := yaml.NewDecoder(strings.NewReader(payload))
		var out []map[string]any
		for {
			var doc any
			err := dec.Decode(&doc)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("decode yaml: %w", err)
			}
			if doc == nil {
				continue
			}
			switch v := doc.(type) {
			case []any:
				for idx, item := range v {
					m, ok := item.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("yaml item %d must be an object", idx)
					}
					out = append(out, m)
				}
			case map[string]any:
				out = append(out, v)
			default:
				return nil, errors.New("yaml document must be an object or list of objects")
			}
		}
		return out, nil
	case "csv":
		if defaultKind == "" {
			return nil, errors.New("csv import requires kind")
		}
		recs, err := csv.NewReader(strings.NewReader(payload)).ReadAll()
		if err != nil {
			return nil, fmt.Errorf("decode csv: %w", err)
		}
		if len(recs) < 2 {
			return nil, errors.New("csv import requires header row and at least one data row")
		}
		headers := recs[0]
		out := make([]map[string]any, 0, len(recs)-1)
		for _, row := range recs[1:] {
			obj := make(map[string]any, len(headers))
			for j, h := range headers {
				key := strings.TrimSpace(h)
				if key == "" || j >= len(row) {
					continue
				}
				obj[key] = row[j]
			}
			out = append(out, obj)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported format %q", format)
	}
}

func (s *Server) handleBranchExport(w http.ResponseWriter, r *http.Request) {
	id, cap, ok := s.branchCtx(w, r)
	if !ok || !s.mustAllowOp(w, cap, "read", "entity.query", "export") {
		return
	}
	if _, ok := s.mustAllowBranch(w, r.Context(), cap, id); !ok {
		return
	}
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	if kind == "" {
		s.badReq(w, "Query parameter kind is required.", "Pass ?kind=<pack.Kind>.")
		return
	}
	if !ownership.AllowsReadScope(cap, kind) {
		s.errJSON(w, http.StatusForbidden, "SCOPE_FORBIDDEN", "Capability denies read access to this kind.", "Request a schema scope covering this kind.")
		return
	}
	format := strings.ToLower(cmpOr(strings.TrimSpace(q.Get("format")), "ndjson"))
	if format != "yaml" && format != "ndjson" && format != "csv" {
		s.badReq(w, fmt.Sprintf("Unsupported export format %q.", format), "Use yaml, ndjson, or csv.")
		return
	}
	ns := cmpOr(strings.TrimSpace(q.Get("namespace")), defaultNamespaceID)
	if _, ok := s.mustAllowNamespace(w, cap, ns); !ok {
		return
	}
	incInt, incObs := cap.AllowsPlane("intended"), cap.AllowsPlane("observed")
	if !incInt && !incObs {
		s.errJSON(w, http.StatusForbidden, "PLANE_FORBIDDEN", "Capability denies reading any plane.", "Add intended or observed to allowed_planes.")
		return
	}

	page, err := s.store.QueryOverlay(r.Context(), kernel.OverlayQuery{
		BranchID: id, NamespaceID: ns, KindID: kind,
		IncludeIntended: incInt, IncludeObserved: incObs,
		Limit: maxBulkExportRecords, CursorKeys: s.cursorKeys, Now: s.now(),
	})
	if !s.ok(w, err, "Export query failed.") {
		return
	}
	items := make([]entityDTO, 0, len(page.Items))
	for _, ev := range page.Items {
		items = append(items, filterEntityDTO(ev, cap, s.secretFields, s.fieldSensitivities))
	}
	s.recordSecurityAuditDetail(r.Context(), "data_exported", cap.PrincipalID, cap.ActorID, "allow", "", r, map[string]any{
		"namespace_id":   ns,
		"branch_id":      id,
		"kind":           kind,
		"format":         format,
		"exported_count": len(items),
	})

	switch format {
	case "yaml":
		body, err := yaml.Marshal(items)
		if err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "YAML encode failed.", "Retry shortly.", true)
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	case "ndjson":
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		enc := json.NewEncoder(w)
		for _, item := range items {
			_ = enc.Encode(item)
		}
	case "csv":
		var buf bytes.Buffer
		if err := writeEntitiesCSV(&buf, items); err != nil {
			s.deny(w, http.StatusInternalServerError, "INTERNAL_ERROR", "", "CSV encode failed.", "Retry shortly.", true)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	}
}

func writeEntitiesCSV(w io.Writer, items []entityDTO) error {
	colSet := map[string]bool{}
	for _, it := range items {
		for k := range it.Intended {
			colSet["intended."+k] = true
		}
		for k := range it.Observed {
			colSet["observed."+k] = true
		}
	}
	extra := make([]string, 0, len(colSet))
	for k := range colSet {
		extra = append(extra, k)
	}
	sort.Strings(extra)
	header := append([]string{"entity_id", "kind_id", "namespace_id"}, extra...)
	cw := csv.NewWriter(w)
	if err := cw.Write(header); err != nil {
		return err
	}
	for _, it := range items {
		row := make([]string, len(header))
		row[0], row[1], row[2] = it.EntityID, it.KindID, it.NamespaceID
		for i, col := range extra {
			if field, ok := strings.CutPrefix(col, "intended."); ok && it.Intended != nil {
				row[i+3] = csvCell(it.Intended[field])
			} else if field, ok := strings.CutPrefix(col, "observed."); ok && it.Observed != nil {
				row[i+3] = csvCell(it.Observed[field])
			}
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func csvCell(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func newUUIDv7String() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x70
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

var _ = slices.Contains[[]string, string]
