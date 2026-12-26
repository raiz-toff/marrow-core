package cli

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
	"go.yaml.in/yaml/v3"
)

type migrationYAMLFile struct {
	FromBundleID string                     `yaml:"from_bundle_id"`
	ToBundleID   string                     `yaml:"to_bundle_id"`
	MigrationID  string                     `yaml:"migration_id"`
	Rules        []kernel.MigrationRuleSpec `yaml:"rules"`
}

// RunWorkspaceUpgrade drives StartSchemaUpgrade -> batched backfill -> CutoverSchemaUpgrade.
func RunWorkspaceUpgrade(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow workspace upgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	migPath := fs.String("migration", "", "Migration YAML path")
	wsDir := fs.String("workspace", "", "Optional workspace directory")
	pubkeys := fs.String("pubkeys", "", "Optional trusted Ed25519 keyring")
	batchSize := fs.Int("batch-size", 500, "Backfill rows per batch")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	rawDSN := strings.TrimSpace(*dsn)
	if rawDSN == "" {
		rawDSN = strings.TrimSpace(os.Getenv("MARROW_DSN"))
	}
	if rawDSN == "" || strings.TrimSpace(*migPath) == "" || *batchSize <= 0 {
		fmt.Fprintln(stderr, "marrow workspace upgrade: --dsn, --migration, and positive --batch-size are required")
		return 2
	}
	migRaw, err := os.ReadFile(*migPath)
	if err != nil {
		fmt.Fprintf(stderr, "marrow workspace upgrade: %v\n", err)
		return 2
	}
	var mig migrationYAMLFile
	if err := yaml.Unmarshal(migRaw, &mig); err != nil || mig.FromBundleID == "" || mig.ToBundleID == "" {
		fmt.Fprintln(stderr, "marrow workspace upgrade: invalid migration YAML (from_bundle_id and to_bundle_id required)")
		return 2
	}
	var plan kernel.BundleDDLPlan
	plan.BundleID = mig.ToBundleID
	if strings.TrimSpace(*wsDir) != "" {
		var pubMap map[string]ed25519.PublicKey
		if strings.TrimSpace(*pubkeys) != "" {
			pubMap, err = loadPubKeys(strings.TrimSpace(*pubkeys))
			if err != nil {
				fmt.Fprintf(stderr, "marrow workspace upgrade: invalid --pubkeys: %v\n", err)
				return 2
			}
		}
		if bundle, diags, err := schema.ResolveWorkspaceBundle(strings.TrimSpace(*wsDir), "", pubMap); err == nil && len(diags) == 0 {
			plan = bundle.DDLPlan
			if plan.BundleID == "" {
				plan.BundleID = mig.ToBundleID
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, rawDSN)
	if err != nil {
		fmt.Fprintf(stderr, "marrow workspace upgrade: %s\n", maskDSNError(err.Error(), rawDSN))
		return 2
	}
	defer store.Close()

	rec, err := store.StartSchemaUpgrade(ctx, kernel.UpgradeSpec{
		TargetBranchID: 0,
		FromBundleID:   mig.FromBundleID,
		ToBundlePlan:   plan,
		MigrationID:    mig.MigrationID,
		MigrationRules: mig.Rules,
	})
	if err != nil {
		fmt.Fprintf(stderr, "marrow workspace upgrade: start failed: %s\n", maskDSNError(err.Error(), rawDSN))
		return 1
	}
	for {
		var processed int
		rec, processed, err = store.RunUpgradeBackfillBatch(ctx, rec.UpgradeID, *batchSize)
		if err != nil {
			fmt.Fprintf(stderr, "marrow workspace upgrade: backfill failed: %s\n", maskDSNError(err.Error(), rawDSN))
			return 1
		}
		if processed == 0 {
			break
		}
	}
	finalRec, err := store.CutoverSchemaUpgrade(ctx, rec.UpgradeID)
	if err != nil {
		violations, _ := store.ListUpgradeViolations(ctx, rec.UpgradeID)
		if *asJSON {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "fail", "upgrade_id": rec.UpgradeID, "error": maskDSNError(err.Error(), rawDSN), "violations": violations})
			return 1
		}
		fmt.Fprintf(stderr, "marrow workspace upgrade: cutover failed (%d violations): %s\n", len(violations), maskDSNError(err.Error(), rawDSN))
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "pass", "upgrade": finalRec})
		return 0
	}
	fmt.Fprintf(stdout, "upgrade %s complete (%s -> %s, status=%s)\n", finalRec.UpgradeID, finalRec.FromBundleID, finalRec.ToBundleID, finalRec.Status)
	return 0
}
