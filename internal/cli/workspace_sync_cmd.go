package cli

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
	"go.yaml.in/yaml/v3"
)

var (
	cliKVPassRe  = regexp.MustCompile(`(?i)(\bpassword\s*=\s*)(?:'[^']*'|\S+)`)
	cliURLPassRe = regexp.MustCompile(`(?i)(postgres(?:ql)?://[^:/\s]+:)([^@\s/]+)(@)`)
)

// RunWorkspaceSync executes "marrow workspace sync" to verify lockfile pins and optionally sync additive DDL.
// It returns 0 on pass, 1 on lockfile/schema/DDL diagnostics, and 2 on CLI flag, I/O, or connection errors.
func RunWorkspaceSync(args []string, stdout, stderr io.Writer) int {
	start := time.Now()
	fs := flag.NewFlagSet("workspace sync", flag.ContinueOnError)
	fs.SetOutput(stderr)

	wsDir := fs.String("workspace", "workspace", "workspace overlay directory (empty skips workspace layer)")
	sysDir := fs.String("system-dir", "", "optional system overlay directory override")
	dsn := fs.String("dsn", "", "optional PostgreSQL connection URL for additive DDL sync")
	pubKeysPath := fs.String("pubkeys", "", "optional trusted Ed25519 public keyring JSON file")
	approveCaps := fs.Bool("approve-capabilities", false, "approve widened extension capabilities and migration rules")
	relock := fs.Bool("relock", false, "update bundle_digest for unchanged extension versions during local authoring")
	checkOnly := fs.Bool("check", false, "verify lockfile and database DDL in read-only mode without writes")
	withStarter := fs.Bool("with-starter-packs", false, "copy reference starter packs (net-dcim, net-ipam, net-topology) if absent")
	lockTimeout := fs.Duration("lock-timeout", 5*time.Second, "PostgreSQL lock_timeout for DDL sync")
	asJSON := fs.Bool("json", false, "emit machine-readable JSON diagnostics")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "marrow workspace sync: unexpected positional arguments")
		return 2
	}
	if *lockTimeout <= 0 {
		fmt.Fprintln(stderr, "marrow workspace sync: --lock-timeout must be positive")
		return 2
	}

	var pubKeys map[string]ed25519.PublicKey
	if strings.TrimSpace(*pubKeysPath) != "" {
		var err error
		pubKeys, err = loadPubKeys(*pubKeysPath)
		if err != nil {
			fmt.Fprintf(stderr, "marrow workspace sync: invalid --pubkeys: %v\n", err)
			return 2
		}
	}

	finish := func(diags []schema.Diagnostic) int {
		if diags == nil {
			diags = []schema.Diagnostic{}
		}
		status := "pass"
		if len(diags) > 0 {
			status = "fail"
		}
		return writeReport(schema.LintReport{
			Tool:        "marrow workspace sync",
			Status:      status,
			ElapsedMs:   time.Since(start).Milliseconds(),
			Diagnostics: diags,
		}, *asJSON, stdout, stderr)
	}

	if *withStarter && strings.TrimSpace(*wsDir) != "" && !*checkOnly {
		if err := copyStarterPacks(strings.TrimSpace(*wsDir)); err != nil {
			fmt.Fprintf(stderr, "marrow workspace sync: starter packs: %v\n", err)
			return 2
		}
	}

	bundle, diags, err := schema.ResolveWorkspaceBundle(*wsDir, *sysDir, pubKeys)
	if err != nil {
		fmt.Fprintf(stderr, "marrow workspace sync: %v\n", err)
		return 2
	}
	if len(diags) > 0 {
		return finish(diags)
	}

	trimmedWS := strings.TrimSpace(*wsDir)
	var lockPath string
	var lf schema.WorkspaceLockfile
	if trimmedWS != "" {
		lockPath = filepath.Join(trimmedWS, "extensions.lock.yaml")
		var lockDiags []schema.Diagnostic
		lf, lockDiags, err = schema.PlanWorkspaceLockfile(bundle, lockPath, schema.SyncLockfileOptions{
			ApproveCapabilities: *approveCaps,
			Relock:              *relock,
			CheckOnly:           *checkOnly,
		})
		if err != nil {
			fmt.Fprintf(stderr, "marrow workspace sync: %v\n", err)
			return 2
		}
		if len(lockDiags) > 0 {
			return finish(lockDiags)
		}
	}

	if rawDSN := strings.TrimSpace(*dsn); rawDSN != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		dbDiags, dbErr := syncOrCheckStoreDDL(ctx, rawDSN, bundle.DDLPlan, *checkOnly, *lockTimeout)
		if dbErr != nil {
			fmt.Fprintf(stderr, "marrow workspace sync: %s\n", maskDSNError(dbErr.Error(), rawDSN))
			return 2
		}
		if len(dbDiags) > 0 {
			return finish(dbDiags)
		}
		if trimmedWS != "" {
			nsDiags, nsErr := syncDeclaredNamespaces(ctx, rawDSN, trimmedWS, *checkOnly)
			if nsErr != nil {
				fmt.Fprintf(stderr, "marrow workspace sync: %s\n", maskDSNError(nsErr.Error(), rawDSN))
				return 2
			}
			if len(nsDiags) > 0 {
				return finish(nsDiags)
			}
		}
	}

	if !*checkOnly && lockPath != "" {
		if err := schema.WriteWorkspaceLockfile(lockPath, lf); err != nil {
			fmt.Fprintf(stderr, "marrow workspace sync: write lockfile: %v\n", err)
			return 2
		}
	}
	return finish(nil)
}

func syncOrCheckStoreDDL(ctx context.Context, dsn string, plan kernel.BundleDDLPlan, checkOnly bool, lockTimeout time.Duration) ([]schema.Diagnostic, error) {
	store, err := kernel.OpenPGStore(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer store.Close()

	if checkOnly {
		kinds, kErr := store.ListActiveKinds(ctx)
		if kErr != nil {
			if kernel.IsSQLState(kErr, "42P01") {
				if len(plan.Kinds) == 0 && len(plan.RelationBindings) == 0 {
					return nil, nil
				}
				return []schema.Diagnostic{unappliedDiag("unbootstrapped database schema")}, nil
			}
			return nil, kErr
		}
		bindings, bErr := store.ListConstraintBindings(ctx, "", "")
		if bErr != nil {
			return nil, bErr
		}
		diags, unapplied := schema.DiffBundleAgainstStore(plan, kinds, bindings)
		if len(unapplied) > 0 {
			diags = append(diags, unappliedDiag(strings.Join(unapplied, ", ")))
		}
		return diags, nil
	}

	if err := store.Bootstrap(ctx); err != nil {
		return nil, err
	}
	kinds, err := store.ListActiveKinds(ctx)
	if err != nil {
		return nil, err
	}
	bindings, err := store.ListConstraintBindings(ctx, "", "")
	if err != nil {
		return nil, err
	}
	if diags, _ := schema.DiffBundleAgainstStore(plan, kinds, bindings); len(diags) > 0 {
		return diags, nil
	}
	if _, err := store.SyncBundleDDL(ctx, plan, lockTimeout); err != nil {
		var ce *kernel.ConstraintError
		if errors.As(err, &ce) {
			return []schema.Diagnostic{{
				Severity:       "error",
				Code:           ce.Code,
				Path:           "postgres",
				ConstraintKind: ce.ConstraintKind,
				Message:        ce.Message,
				FixHint:        ce.FixHint,
				Retryable:      ce.Code == "DDL_LOCK_TIMEOUT",
			}}, nil
		}
		return nil, err
	}
	return nil, nil
}

func unappliedDiag(summary string) schema.Diagnostic {
	return schema.Diagnostic{
		Severity:       "error",
		Code:           "WORKSPACE_DDL_UNAPPLIED",
		Path:           "postgres",
		ConstraintKind: "schema_ddl_sync",
		Message:        fmt.Sprintf("Active Schema Pack DDL is unapplied in PostgreSQL (%s).", summary),
		FixHint:        "Run 'marrow workspace sync --dsn <url>' without --check to apply additive DDL.",
	}
}

func maskDSNError(msg, rawDSN string) string {
	out := cliURLPassRe.ReplaceAllString(cliKVPassRe.ReplaceAllString(msg, "${1}***"), "${1}***${3}")
	if u, err := url.Parse(rawDSN); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			out = strings.ReplaceAll(out, pw, "***")
			out = strings.ReplaceAll(out, url.QueryEscape(pw), "***")
		}
	}
	if m := cliKVPassRe.FindStringSubmatch(rawDSN); len(m) == 2 {
		if pw := strings.Trim(strings.TrimPrefix(m[0], m[1]), "'"); pw != "" {
			out = strings.ReplaceAll(out, pw, "***")
		}
	}
	return out
}

func copyStarterPacks(wsDir string) error {
	srcRoot := findStarterPacksDir()
	if srcRoot == "" {
		return errors.New("starter packs directory examples/reference/packs not found")
	}
	dstRoot := filepath.Join(wsDir, "packs")
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"net-dcim", "net-ipam", "net-topology"} {
		src := filepath.Join(srcRoot, name)
		dst := filepath.Join(dstRoot, name)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if err := copyDirRecursive(src, dst); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
	}
	return nil
}

func findStarterPacksDir() string {
	var bases []string
	if cwd, err := os.Getwd(); err == nil {
		bases = append(bases, cwd)
	}
	if exe, err := os.Executable(); err == nil {
		bases = append(bases, filepath.Dir(exe))
	}
	for _, b := range bases {
		cur := b
		for range 5 {
			cand := filepath.Join(cur, "examples", "reference", "packs")
			if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
				return cand
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return ""
}

func copyDirRecursive(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}

type namespacesManifest struct {
	APIVersion string `yaml:"api_version"`
	Namespaces []struct {
		Name                 string `yaml:"name"`
		Description          string `yaml:"description"`
		Enforce4EyesOnAdmins bool   `yaml:"enforce_4eyes_on_admins"`
		Archived             bool   `yaml:"archived"`
	} `yaml:"namespaces"`
}

func syncDeclaredNamespaces(ctx context.Context, dsn, wsDir string, checkOnly bool) ([]schema.Diagnostic, error) {
	path := filepath.Join(wsDir, "namespaces.yaml")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m namespacesManifest
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return []schema.Diagnostic{{Severity: "error", Code: "INVALID_NAMESPACES_MANIFEST", Path: path, Message: err.Error(), FixHint: "Fix namespaces.yaml syntax."}}, nil
	}
	if m.APIVersion != "marrow.namespaces/v1" {
		return []schema.Diagnostic{{Severity: "error", Code: "INVALID_NAMESPACES_VERSION", Path: path, Message: "api_version must be marrow.namespaces/v1.", FixHint: "Set api_version: marrow.namespaces/v1."}}, nil
	}
	store, err := kernel.OpenPGStore(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	existing, err := store.ListNamespaces(ctx, true)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]kernel.NamespaceRecord, len(existing))
	for _, n := range existing {
		byName[n.Name] = n
	}
	var diags []schema.Diagnostic
	for _, spec := range m.Namespaces {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			continue
		}
		cur, exists := byName[name]
		if !exists {
			if checkOnly {
				diags = append(diags, schema.Diagnostic{Severity: "error", Code: "NAMESPACE_UNSYNCED", Path: path, Message: fmt.Sprintf("Namespace %q is missing in PostgreSQL.", name), FixHint: "Run workspace sync without --check."})
				continue
			}
			if _, err := store.CreateNamespace(ctx, kernel.NamespaceRecord{Name: name, Description: spec.Description, Enforce4EyesOnAdmins: spec.Enforce4EyesOnAdmins}); err != nil {
				return nil, err
			}
			continue
		}
		if cur.Description != spec.Description || cur.Enforce4EyesOnAdmins != spec.Enforce4EyesOnAdmins || (cur.ArchivedAt != nil) != spec.Archived {
			if checkOnly {
				diags = append(diags, schema.Diagnostic{Severity: "error", Code: "NAMESPACE_UNSYNCED", Path: path, Message: fmt.Sprintf("Namespace %q differs from namespaces.yaml.", name), FixHint: "Run workspace sync without --check."})
				continue
			}
			desc, enf, arch := spec.Description, spec.Enforce4EyesOnAdmins, spec.Archived
			if _, err := store.UpdateNamespace(ctx, cur.NamespaceID, &desc, &enf, &arch); err != nil {
				return nil, err
			}
		}
	}
	return diags, nil
}
