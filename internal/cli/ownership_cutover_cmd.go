package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const (
	ownershipCutoverTool  = "marrow ownership cutover"
	defaultCutoverActorID = "cli:operator"
)

var (
	cutoverUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	cutoverIntRe  = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)$`)
)

type ownershipCutoverReport struct {
	Tool             string              `json:"tool"`
	Status           string              `json:"status"`
	ElapsedMs        int64               `json:"elapsed_ms"`
	HTTPStatus       int                 `json:"http_status,omitempty"`
	ErrorCode        string              `json:"error_code,omitempty"`
	Message          string              `json:"message,omitempty"`
	FixHint          string              `json:"fix_hint,omitempty"`
	Replayed         bool                `json:"replayed"`
	Mode             string              `json:"mode,omitempty"`
	KindID           string              `json:"kind_id,omitempty"`
	FromPrincipalID  string              `json:"from_principal_id,omitempty"`
	ToPrincipalID    string              `json:"to_principal_id,omitempty"`
	AffectedEntities int                 `json:"affected_entities"`
	AffectedFields   int                 `json:"affected_fields"`
	SnapshotSeq      int64               `json:"snapshot_seq"`
	SnapshotID       string              `json:"snapshot_id,omitempty"`
	ProvenanceID     string              `json:"provenance_id,omitempty"`
	OutboxSeq        *int64              `json:"outbox_seq,omitempty"`
	Diagnostics      []schema.Diagnostic `json:"diagnostics"`
}

// RunOwnershipCutover executes "marrow ownership cutover" to transfer or release managed_fields authority on main.
// It returns 0 on HTTPStatus 200, 1 on store or cutover failure, and 2 on CLI flag or validation errors.
func RunOwnershipCutover(args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	dsn, req, asJSON, err := buildOwnershipCutoverRequest(args, os.Getenv)
	if err != nil {
		return writeCutoverError(
			start, asJSON, 0, "INVALID_ARGUMENTS", "cli_flags",
			err.Error(), "Pass --dsn (or MARROW_DSN), --kind, and --from with valid filter flags.",
			false, 2, stdout, stderr,
		)
	}

	if suffix, rErr := randomHex(8); rErr == nil {
		req.CausalRequestID = "cli_cutover_" + suffix
	} else {
		req.CausalRequestID = "cli_cutover"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := kernel.OpenPGStore(ctx, dsn)
	if err != nil {
		return writeCutoverError(
			start, asJSON, 0, "STORE_OPEN_FAILED", "postgres",
			maskDSNError(err.Error(), dsn),
			"Verify --dsn or MARROW_DSN points to a reachable PostgreSQL 18 instance.",
			true, 1, stdout, stderr,
		)
	}
	defer store.Close()

	res, err := store.CutoverManagedFields(ctx, req)
	if err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) {
			code := ce.Code
			if code == "" {
				code = "CUTOVER_FAILED"
			}
			cKind := ce.ConstraintKind
			if cKind == "" {
				cKind = "managed_fields"
			}
			hint := ce.FixHint
			if hint == "" {
				hint = "Verify the target kind, equality filters, and active field owners."
			}
			return writeCutoverError(
				start, asJSON, 0, code, cKind,
				maskDSNError(ce.Message, dsn), hint, false, 1, stdout, stderr,
			)
		}
		return writeCutoverError(
			start, asJSON, 0, "CUTOVER_FAILED", "managed_fields",
			maskDSNError(err.Error(), dsn),
			"Verify the schema kind is registered and PostgreSQL 18 is healthy.",
			false, 1, stdout, stderr,
		)
	}

	if res.HTTPStatus != 200 {
		code := res.ErrorCode
		if code == "" {
			code = "CUTOVER_REJECTED"
		}
		msg := res.Message
		if msg == "" {
			msg = fmt.Sprintf("ownership cutover rejected with HTTP status %d", res.HTTPStatus)
		}
		hint := res.FixHint
		if hint == "" {
			hint = "Verify --kind, --from, --to or --release, and filter arguments."
		}
		rep := populateCutoverReport(start, "fail", req, res)
		rep.ErrorCode = code
		rep.Message = maskDSNError(msg, dsn)
		rep.FixHint = hint
		rep.Diagnostics = []schema.Diagnostic{{
			Severity:       "error",
			Code:           code,
			Path:           "managed_fields",
			ConstraintKind: "ownership_cutover",
			Message:        rep.Message,
			FixHint:        hint,
		}}
		return emitCutoverReport(rep, asJSON, 1, stdout, stderr)
	}

	rep := populateCutoverReport(start, "pass", req, res)
	return emitCutoverReport(rep, asJSON, 0, stdout, stderr)
}

func buildOwnershipCutoverRequest(
	args []string,
	getenv func(string) string,
) (string, kernel.OwnershipCutoverRequest, bool, error) {
	asJSON := detectCutoverJSONFlag(args)
	var req kernel.OwnershipCutoverRequest
	var (
		dsn, toRaw, principalRaw string
		dsnSet, toSet            bool
		release, principalSet    bool
		namespaceSet             bool
		rawEntityIDs, rawFields  []string
		rawEqs                   []string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		var val string
		var err error
		switch {
		case arg == "--json" || strings.HasPrefix(arg, "--json="):
			asJSON, err = parseCutoverBoolFlag(arg, "--json")
		case arg == "--release" || strings.HasPrefix(arg, "--release="):
			release, err = parseCutoverBoolFlag(arg, "--release")
		case arg == "--dsn" || strings.HasPrefix(arg, "--dsn="):
			dsn, err = parseFlagValue(args, &i, "--dsn")
			dsnSet = true
		case arg == "--kind" || strings.HasPrefix(arg, "--kind="):
			req.KindID, err = parseFlagValue(args, &i, "--kind")
		case arg == "--from" || strings.HasPrefix(arg, "--from="):
			req.FromPrincipalID, err = parseFlagValue(args, &i, "--from")
		case arg == "--to" || strings.HasPrefix(arg, "--to="):
			toRaw, err = parseFlagValue(args, &i, "--to")
			toSet = true
		case arg == "--namespace" || strings.HasPrefix(arg, "--namespace="):
			req.NamespaceID, err = parseFlagValue(args, &i, "--namespace")
			namespaceSet = true
		case arg == "--entity-id" || strings.HasPrefix(arg, "--entity-id="):
			val, err = parseFlagValue(args, &i, "--entity-id")
			rawEntityIDs = append(rawEntityIDs, val)
		case arg == "--eq" || strings.HasPrefix(arg, "--eq="):
			val, err = parseFlagValue(args, &i, "--eq")
			rawEqs = append(rawEqs, val)
		case arg == "--fields" || strings.HasPrefix(arg, "--fields="):
			val, err = parseFlagValue(args, &i, "--fields")
			rawFields = append(rawFields, val)
		case arg == "--principal" || strings.HasPrefix(arg, "--principal="):
			principalRaw, err = parseFlagValue(args, &i, "--principal")
			principalSet = true
		case arg == "--rationale" || strings.HasPrefix(arg, "--rationale="):
			req.RationaleRef, err = parseFlagValue(args, &i, "--rationale")
		case arg == "--idempotency-key" || strings.HasPrefix(arg, "--idempotency-key="):
			req.IdempotencyKey, err = parseFlagValue(args, &i, "--idempotency-key")
		case strings.HasPrefix(arg, "-"):
			return "", req, asJSON, fmt.Errorf("unknown flag %q", arg)
		default:
			return "", req, asJSON, fmt.Errorf("unexpected positional argument %q", arg)
		}
		if err != nil {
			return "", req, asJSON, err
		}
	}

	if !dsnSet && getenv != nil {
		dsn = getenv("MARROW_DSN")
	}
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return "", req, asJSON, errors.New("--dsn (or MARROW_DSN) is required")
	}

	req.KindID = strings.TrimSpace(req.KindID)
	if req.KindID == "" {
		return "", req, asJSON, errors.New("--kind is required")
	}

	req.FromPrincipalID = strings.TrimSpace(req.FromPrincipalID)
	if req.FromPrincipalID == "" {
		return "", req, asJSON, errors.New("--from is required")
	}

	if release {
		if strings.TrimSpace(toRaw) != "" {
			return "", req, asJSON, errors.New("--release cannot be combined with --to")
		}
		req.Mode = "release"
		req.ToPrincipalID = ""
	} else {
		req.Mode = "transfer"
		if toSet {
			req.ToPrincipalID = strings.TrimSpace(toRaw)
			if req.ToPrincipalID == "" {
				return "", req, asJSON, errors.New("--to must not be empty")
			}
		} else {
			req.ToPrincipalID = kernel.MarrowLocalOwnerSentinel
		}
	}

	req.NamespaceID = strings.TrimSpace(req.NamespaceID)
	if namespaceSet && req.NamespaceID == "" {
		return "", req, asJSON, errors.New("--namespace must not be empty")
	}
	if req.NamespaceID != "" && !cutoverUUIDRe.MatchString(req.NamespaceID) {
		return "", req, asJSON, fmt.Errorf("invalid --namespace UUID %q", req.NamespaceID)
	}

	entityIDs, err := parseCutoverEntityIDs(rawEntityIDs)
	if err != nil {
		return "", req, asJSON, err
	}
	req.EntityIDs = entityIDs

	eqFilters, err := parseCutoverEqualsFilters(rawEqs)
	if err != nil {
		return "", req, asJSON, err
	}
	req.EqualsFilters = eqFilters

	fields, err := parseCutoverFields(rawFields)
	if err != nil {
		return "", req, asJSON, err
	}
	req.Fields = fields

	if principalSet {
		req.PrincipalID = strings.TrimSpace(principalRaw)
		if req.PrincipalID == "" {
			return "", req, asJSON, errors.New("--principal must not be empty")
		}
	} else {
		req.PrincipalID = defaultCutoverActorID
	}

	req.Plane = "intended"
	req.PrincipalType = "human"
	req.RationaleRef = strings.TrimSpace(req.RationaleRef)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	return dsn, req, asJSON, nil
}

func detectCutoverJSONFlag(args []string) bool {
	asJSON := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		switch arg {
		case "--json", "--json=true":
			asJSON = true
		case "--json=false":
			asJSON = false
		}
	}
	return asJSON
}

func parseCutoverBoolFlag(arg, name string) (bool, error) {
	if arg == name {
		return true, nil
	}
	raw := strings.TrimPrefix(arg, name+"=")
	switch raw {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean value %q for %s", raw, name)
	}
}

func parseCutoverEntityIDs(rawList []string) ([]string, error) {
	if len(rawList) == 0 {
		return nil, nil
	}
	var out []string
	for _, raw := range rawList {
		if strings.TrimSpace(raw) == "" {
			return nil, errors.New("--entity-id must not be empty")
		}
		for _, part := range strings.Split(raw, ",") {
			id := strings.TrimSpace(part)
			if id == "" {
				return nil, errors.New("--entity-id contains an empty UUID")
			}
			if !cutoverUUIDRe.MatchString(id) {
				return nil, fmt.Errorf("invalid --entity-id UUID %q", id)
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func parseCutoverEqualsFilters(rawList []string) (map[string]any, error) {
	if len(rawList) == 0 {
		return nil, nil
	}
	filters := make(map[string]any, len(rawList))
	for _, raw := range rawList {
		rawKey, rawVal, ok := strings.Cut(raw, "=")
		field := strings.TrimSpace(rawKey)
		if !ok || field == "" {
			return nil, fmt.Errorf("invalid --eq %q: expected field=value", raw)
		}
		if _, dup := filters[field]; dup {
			return nil, fmt.Errorf("duplicate --eq filter for field %q", field)
		}
		filters[field] = coerceCutoverEqValue(rawVal)
	}
	return filters, nil
}

func coerceCutoverEqValue(raw string) any {
	if raw == "true" {
		return true
	}
	if raw == "false" {
		return false
	}
	if cutoverUUIDRe.MatchString(raw) {
		return raw
	}
	if cutoverIntRe.MatchString(raw) {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n
		}
	}
	return raw
}

func parseCutoverFields(rawList []string) ([]string, error) {
	if len(rawList) == 0 {
		return nil, nil
	}
	var out []string
	for _, raw := range rawList {
		if strings.TrimSpace(raw) == "" {
			return nil, errors.New("--fields must not be empty")
		}
		for _, part := range strings.Split(raw, ",") {
			field := strings.TrimSpace(part)
			if field == "" {
				return nil, errors.New("--fields contains an empty field name")
			}
			if !slices.Contains(out, field) {
				out = append(out, field)
			}
		}
	}
	return out, nil
}

func populateCutoverReport(
	start time.Time,
	status string,
	req kernel.OwnershipCutoverRequest,
	res kernel.OwnershipCutoverResult,
) ownershipCutoverReport {
	mode := res.Mode
	if mode == "" {
		mode = req.Mode
	}
	kindID := res.KindID
	if kindID == "" {
		kindID = req.KindID
	}
	fromID := res.FromPrincipalID
	if fromID == "" {
		fromID = req.FromPrincipalID
	}
	toID := res.ToPrincipalID
	if toID == "" && mode != "release" {
		toID = req.ToPrincipalID
	}
	return ownershipCutoverReport{
		Tool:             ownershipCutoverTool,
		Status:           status,
		ElapsedMs:        time.Since(start).Milliseconds(),
		HTTPStatus:       res.HTTPStatus,
		ErrorCode:        res.ErrorCode,
		Message:          res.Message,
		FixHint:          res.FixHint,
		Replayed:         res.Replayed,
		Mode:             mode,
		KindID:           kindID,
		FromPrincipalID:  fromID,
		ToPrincipalID:    toID,
		AffectedEntities: res.AffectedEntities,
		AffectedFields:   res.AffectedFields,
		SnapshotSeq:      res.SnapshotSeq,
		SnapshotID:       res.SnapshotID,
		ProvenanceID:     res.ProvenanceID,
		OutboxSeq:        res.OutboxSeq,
		Diagnostics:      []schema.Diagnostic{},
	}
}

func writeCutoverError(
	start time.Time,
	asJSON bool,
	httpStatus int,
	code, constraintKind, msg, hint string,
	retryable bool,
	exitCode int,
	stdout, stderr io.Writer,
) int {
	rep := ownershipCutoverReport{
		Tool:       ownershipCutoverTool,
		Status:     "fail",
		ElapsedMs:  time.Since(start).Milliseconds(),
		HTTPStatus: httpStatus,
		ErrorCode:  code,
		Message:    msg,
		FixHint:    hint,
		Diagnostics: []schema.Diagnostic{{
			Severity:       "error",
			Code:           code,
			Path:           "cli",
			ConstraintKind: constraintKind,
			Message:        msg,
			FixHint:        hint,
			Retryable:      retryable,
		}},
	}
	return emitCutoverReport(rep, asJSON, exitCode, stdout, stderr)
}

func emitCutoverReport(
	rep ownershipCutoverReport,
	asJSON bool,
	exitCode int,
	stdout, stderr io.Writer,
) int {
	if rep.Diagnostics == nil {
		rep.Diagnostics = []schema.Diagnostic{}
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "%s: encode JSON output: %v\n", ownershipCutoverTool, err)
			return 2
		}
		return exitCode
	}
	if rep.Status != "pass" {
		if exitCode == 2 {
			fmt.Fprintf(stderr, "%s: %s\n", ownershipCutoverTool, rep.Message)
			return exitCode
		}
		if rep.FixHint != "" {
			fmt.Fprintf(stderr, "%s: [%s] %s (hint: %s)\n", ownershipCutoverTool, rep.ErrorCode, rep.Message, rep.FixHint)
		} else {
			fmt.Fprintf(stderr, "%s: [%s] %s\n", ownershipCutoverTool, rep.ErrorCode, rep.Message)
		}
		return exitCode
	}
	if rep.Mode == "release" {
		fmt.Fprintf(
			stdout,
			"PASS ownership cutover (mode=release kind=%s from=%s entities=%d fields=%d snapshot=%s provenance=%s)\n",
			rep.KindID, rep.FromPrincipalID, rep.AffectedEntities, rep.AffectedFields, rep.SnapshotID, rep.ProvenanceID,
		)
		return 0
	}
	fmt.Fprintf(
		stdout,
		"PASS ownership cutover (mode=%s kind=%s from=%s to=%s entities=%d fields=%d snapshot=%s provenance=%s)\n",
		rep.Mode, rep.KindID, rep.FromPrincipalID, rep.ToPrincipalID, rep.AffectedEntities, rep.AffectedFields, rep.SnapshotID, rep.ProvenanceID,
	)
	return 0
}
