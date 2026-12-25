package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/marrow-nsot/marrow/internal/schema"
)

const (
	packTestUsage = "usage: marrow pack test (--dsn <url> | --ephemeral-pg18) [--workspace <dir>] [--pubkeys <file>] [--json] <dir>"
	pg18Image     = "docker.io/library/postgres:18"
)

// RunPackTest executes "marrow pack test (--dsn <url> | --ephemeral-pg18) [--workspace <dir>] [--pubkeys <file>] [--json] <dir>".
// It returns 0 on pass, 1 on test or lint violations, and 2 on usage, I/O, or connection errors.
func RunPackTest(args []string, stdout, stderr io.Writer) int {
	asJSON := false
	ephemeral := false
	hasDSN := false
	hasWorkspace := false
	dsn := ""
	workspaceDir := ""
	pubKeysPath := ""
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--ephemeral-pg18":
			ephemeral = true
		case arg == "--dsn":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "missing URL for --dsn")
				return 2
			}
			i++
			dsn = args[i]
			hasDSN = true
		case strings.HasPrefix(arg, "--dsn="):
			dsn = strings.TrimPrefix(arg, "--dsn=")
			hasDSN = true
		case arg == "--workspace":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "missing directory for --workspace")
				return 2
			}
			i++
			workspaceDir = args[i]
			hasWorkspace = true
		case strings.HasPrefix(arg, "--workspace="):
			workspaceDir = strings.TrimPrefix(arg, "--workspace=")
			hasWorkspace = true
		case arg == "--pubkeys":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "missing file path for --pubkeys")
				return 2
			}
			i++
			pubKeysPath = args[i]
		case strings.HasPrefix(arg, "--pubkeys="):
			pubKeysPath = strings.TrimPrefix(arg, "--pubkeys=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "unknown flag %q\n", arg)
			return 2
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 1 {
		fmt.Fprintln(stderr, packTestUsage)
		return 2
	}
	if hasDSN == ephemeral {
		fmt.Fprintln(stderr, "specify exactly one of --dsn or --ephemeral-pg18")
		return 2
	}
	if hasDSN && strings.TrimSpace(dsn) == "" {
		fmt.Fprintln(stderr, "missing URL for --dsn")
		return 2
	}
	if hasWorkspace && strings.TrimSpace(workspaceDir) == "" {
		fmt.Fprintln(stderr, "missing directory for --workspace")
		return 2
	}

	opts := schema.PackTestOptions{DSN: dsn, WorkspaceDir: workspaceDir}
	if pubKeysPath != "" {
		keys, err := loadPubKeys(pubKeysPath)
		if err != nil {
			fmt.Fprintf(stderr, "failed to load --pubkeys: %v\n", err)
			return 2
		}
		opts.PubKeys = keys
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if ephemeral {
		ephemDSN, cleanup, err := startEphemeralPG18(ctx)
		if cleanup != nil {
			defer cleanup()
		}
		if err != nil {
			fmt.Fprintf(stderr, "ephemeral pg18 error: %v\n", err)
			return 2
		}
		opts.DSN = ephemDSN
	}

	report, err := schema.RunPackTest(ctx, positional[0], opts)
	if err != nil {
		fmt.Fprintf(stderr, "pack test error: %v\n", err)
		return 2
	}
	return writeReport(report, asJSON, stdout, stderr)
}

func startEphemeralPG18(ctx context.Context) (string, func(), error) {
	runtime, err := detectContainerRuntime()
	if err != nil {
		return "", nil, err
	}
	port, err := findFreeLoopbackPort()
	if err != nil {
		return "", nil, err
	}
	suffix, err := randomHex(8)
	if err != nil {
		return "", nil, err
	}
	password, err := randomHex(16)
	if err != nil {
		return "", nil, err
	}

	cname := "marrow-ephemeral-pg18-" + suffix
	cleanup := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = exec.CommandContext(cleanCtx, runtime, "rm", "-f", "-v", cname).Run()
	}

	publish := fmt.Sprintf("127.0.0.1:%d:5432", port)
	runCmd := exec.CommandContext(
		ctx,
		runtime, "run", "-d",
		"--name", cname,
		"-e", "POSTGRES_USER=marrow",
		"-e", "POSTGRES_PASSWORD="+password,
		"-e", "POSTGRES_DB=marrow",
		"-p", publish,
		pg18Image,
	)
	if out, err := runCmd.CombinedOutput(); err != nil {
		return "", cleanup, fmt.Errorf("%s run failed: %w: %s", runtime, err, strings.TrimSpace(string(out)))
	}

	if err := waitPGReady(ctx, runtime, cname); err != nil {
		return "", cleanup, err
	}

	dsn := fmt.Sprintf("postgres://marrow:%s@127.0.0.1:%d/marrow?sslmode=disable", password, port)
	return dsn, cleanup, nil
}

func detectContainerRuntime() (string, error) {
	for _, bin := range []string{"podman", "docker"} {
		if path, err := exec.LookPath(bin); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("neither podman nor docker found in PATH")
}

func findFreeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func waitPGReady(ctx context.Context, runtime, cname string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		check := exec.CommandContext(ctx, runtime, "exec", cname, "pg_isready", "-h", "127.0.0.1", "-U", "marrow", "-d", "marrow")
		if err := check.Run(); err == nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for %s to accept connections", cname)
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
