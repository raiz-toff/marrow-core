package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
)

// RunDBMaintenance runs optional GC compaction and slot-index bloat maintenance.
func RunDBMaintenance(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow db maintenance", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	threshold := fs.Float64("bloat-threshold", 40.0, "Estimated index bloat percentage threshold")
	dryRun := fs.Bool("dry-run", false, "Inspect bloat without running REINDEX INDEX CONCURRENTLY")
	runGC := fs.Bool("gc", false, "Run GC batch including 90-day resolved drift compaction")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	rawDSN := firstStr(strings.TrimSpace(*dsn), strings.TrimSpace(os.Getenv("MARROW_DSN")))
	if rawDSN == "" || *threshold < 0 || *threshold > 100 {
		fmt.Fprintln(stderr, "marrow db maintenance: --dsn (or MARROW_DSN) and --bloat-threshold in 0..100 are required")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, rawDSN)
	if err != nil {
		fmt.Fprintf(stderr, "marrow db maintenance: %s\n", maskDSNError(err.Error(), rawDSN))
		return 2
	}
	defer store.Close()

	var gcRep *kernel.GCReport
	if *runGC {
		r, err := store.RunGCBatch(ctx, kernel.GCConfig{Now: time.Now().UTC()})
		if err != nil {
			fmt.Fprintf(stderr, "marrow db maintenance: gc failed: %s\n", maskDSNError(err.Error(), rawDSN))
			return 1
		}
		gcRep = &r
	}
	maintRep, err := store.RunSlotMaintenance(ctx, *threshold, *dryRun)
	if err != nil {
		fmt.Fprintf(stderr, "marrow db maintenance: slot maintenance failed: %s\n", maskDSNError(err.Error(), rawDSN))
		return 1
	}
	if *asJSON {
		out := map[string]any{"status": "ok", "maintenance": maintRep}
		if gcRep != nil {
			out["gc"] = gcRep
		}
		_ = json.NewEncoder(stdout).Encode(out)
		return 0
	}
	fmt.Fprintf(stdout, "maintenance: checked=%d reindexed=%d dry_run=%v\n", len(maintRep.Stats), len(maintRep.Reindexed), maintRep.DryRun)
	if gcRep != nil {
		fmt.Fprintf(stdout, "gc: purged_resolved_drift=%d purged_slot_rows=%d purged_idempotency=%d\n", gcRep.PurgedResolvedDrift, gcRep.PurgedSlotRows, gcRep.PurgedIdempotency)
	}
	return 0
}

// RunDBRotateRestoreEpoch rotates kernel_meta.restore_epoch to invalidate stale outbox cursors after PITR.
func RunDBRotateRestoreEpoch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow db rotate-restore-epoch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dsn := fs.String("dsn", "", "PostgreSQL connection URL")
	asJSON := fs.Bool("json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	rawDSN := firstStr(strings.TrimSpace(*dsn), strings.TrimSpace(os.Getenv("MARROW_DSN")))
	if rawDSN == "" {
		fmt.Fprintln(stderr, "marrow db rotate-restore-epoch: --dsn (or MARROW_DSN) is required")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := kernel.OpenPGStore(ctx, rawDSN)
	if err != nil {
		fmt.Fprintf(stderr, "marrow db rotate-restore-epoch: %s\n", maskDSNError(err.Error(), rawDSN))
		return 2
	}
	defer store.Close()

	oldEpoch, newEpoch, err := store.RotateRestoreEpoch(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "marrow db rotate-restore-epoch: %s\n", maskDSNError(err.Error(), rawDSN))
		return 1
	}
	if *asJSON {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"status": "ok", "old_restore_epoch": oldEpoch, "new_restore_epoch": newEpoch})
		return 0
	}
	fmt.Fprintf(stdout, "rotated restore_epoch: %s -> %s\n", oldEpoch, newEpoch)
	return 0
}
