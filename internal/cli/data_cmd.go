package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxDataCLIFileBytes = 4 << 20

// RunDataImport executes "marrow data import" against POST /v1/branches/{id}/import.
func RunDataImport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow data import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "http://127.0.0.1:8080", "Marrow server URL")
	branch := fs.Int64("branch", 0, "Target branch id")
	createBranch := fs.String("create-branch", "", "Open a new branch with this name instead of writing to --branch")
	format := fs.String("format", "", "Input format: yaml, ndjson, or csv")
	kind := fs.String("kind", "", "Default Schema Kind id (required for CSV)")
	namespace := fs.String("namespace", "", "Target namespace UUID")
	filePath := fs.String("file", "", "Path to input data file")
	token := fs.String("token", "", "Bearer token (or MARROW_TOKEN)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	if strings.TrimSpace(*filePath) == "" {
		fmt.Fprintln(stderr, "marrow data import: --file is required")
		return 2
	}
	if *branch < 0 {
		fmt.Fprintln(stderr, "marrow data import: --branch must be non-negative")
		return 2
	}
	tok := firstStr(strings.TrimSpace(*token), strings.TrimSpace(os.Getenv("MARROW_TOKEN")))
	if tok == "" {
		fmt.Fprintln(stderr, "marrow data import: --token or MARROW_TOKEN is required")
		return 2
	}
	raw, err := os.ReadFile(*filePath)
	if err != nil {
		fmt.Fprintf(stderr, "marrow data import: read file: %v\n", err)
		return 2
	}
	if len(raw) > maxDataCLIFileBytes {
		fmt.Fprintln(stderr, "marrow data import: file exceeds 4 MiB limit")
		return 2
	}
	fmtName := inferDataFormat(*format, *filePath)
	if fmtName == "" {
		fmt.Fprintln(stderr, "marrow data import: --format must be yaml, ndjson, or csv")
		return 2
	}
	body, _ := json.Marshal(map[string]any{
		"format":             fmtName,
		"kind":               strings.TrimSpace(*kind),
		"namespace_id":       strings.TrimSpace(*namespace),
		"create_branch_name": strings.TrimSpace(*createBranch),
		"payload":            string(raw),
	})
	endpoint := fmt.Sprintf("%s/v1/branches/%d/import", strings.TrimRight(*baseURL, "/"), *branch)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(stderr, "marrow data import: %v\n", err)
		return 2
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "marrow data import: request failed: %v\n", err)
		return 2
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxDataCLIFileBytes))
	_, _ = stdout.Write(respBody)
	if resp.StatusCode >= 400 {
		return 1
	}
	return 0
}

// RunDataExport executes "marrow data export" against GET /v1/branches/{id}/export.
func RunDataExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("marrow data export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "http://127.0.0.1:8080", "Marrow server URL")
	branch := fs.Int64("branch", 0, "Source branch id")
	kind := fs.String("kind", "", "Schema Kind id (required)")
	format := fs.String("format", "ndjson", "Output format: yaml, ndjson, or csv")
	namespace := fs.String("namespace", "", "Namespace UUID")
	outPath := fs.String("out", "", "Optional output file path")
	token := fs.String("token", "", "Bearer token (or MARROW_TOKEN)")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	if strings.TrimSpace(*kind) == "" || *branch < 0 {
		fmt.Fprintln(stderr, "marrow data export: --kind and non-negative --branch are required")
		return 2
	}
	tok := firstStr(strings.TrimSpace(*token), strings.TrimSpace(os.Getenv("MARROW_TOKEN")))
	if tok == "" {
		fmt.Fprintln(stderr, "marrow data export: --token or MARROW_TOKEN is required")
		return 2
	}
	q := url.Values{}
	q.Set("kind", strings.TrimSpace(*kind))
	q.Set("format", strings.ToLower(strings.TrimSpace(*format)))
	if ns := strings.TrimSpace(*namespace); ns != "" {
		q.Set("namespace", ns)
	}
	endpoint := fmt.Sprintf("%s/v1/branches/%d/export?%s", strings.TrimRight(*baseURL, "/"), *branch, q.Encode())
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		fmt.Fprintf(stderr, "marrow data export: %v\n", err)
		return 2
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "marrow data export: request failed: %v\n", err)
		return 2
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 400 {
		_, _ = stderr.Write(data)
		return 1
	}
	if p := strings.TrimSpace(*outPath); p != "" {
		if err := os.WriteFile(p, data, 0o600); err != nil {
			fmt.Fprintf(stderr, "marrow data export: write file: %v\n", err)
			return 2
		}
		return 0
	}
	_, _ = stdout.Write(data)
	return 0
}

func inferDataFormat(flagVal, path string) string {
	switch strings.ToLower(strings.TrimSpace(flagVal)) {
	case "yaml", "yml":
		return "yaml"
	case "ndjson", "jsonl":
		return "ndjson"
	case "csv":
		return "csv"
	case "":
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml":
			return "yaml"
		case ".ndjson", ".jsonl":
			return "ndjson"
		case ".csv":
			return "csv"
		}
	}
	return ""
}

func firstStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
