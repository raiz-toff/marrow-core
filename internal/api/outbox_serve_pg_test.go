package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
)

type recordingSink struct {
	mu          sync.Mutex
	delivered   []kernel.OutboxEvent
	failEventID string
	failRemain  int
	attempts    map[string]int
	notify      chan struct{}
}

func newRecordingSink() *recordingSink {
	return &recordingSink{
		attempts: make(map[string]int),
		notify:   make(chan struct{}, 16),
	}
}

func (s *recordingSink) Deliver(_ context.Context, ev kernel.OutboxEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts[ev.EventID]++
	if s.failEventID == ev.EventID && s.failRemain > 0 {
		s.failRemain--
		return errors.New("transient sink error for vault://team/prod/token")
	}
	s.delivered = append(s.delivered, ev)
	select {
	case s.notify <- struct{}{}:
	default:
	}
	return nil
}

func (s *recordingSink) snapshot() ([]kernel.OutboxEvent, map[string]int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	evs := make([]kernel.OutboxEvent, len(s.delivered))
	copy(evs, s.delivered)
	att := make(map[string]int, len(s.attempts))
	for k, v := range s.attempts {
		att[k] = v
	}
	return evs, att
}

type silentListenStore struct {
	kernel.KernelStore
}

func (s silentListenStore) ListenOutbox(ctx context.Context, _ func()) error {
	<-ctx.Done()
	return nil
}

func testDSNWithSearchPath(t *testing.T, dsn, schema string) string {
	t.Helper()
	qSchema, err := kernel.QuoteIdentifier(schema)
	if err != nil {
		t.Fatalf("QuoteIdentifier(%q): %v", schema, err)
	}
	sp := qSchema + ",public"
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		q := u.Query()
		q.Set("search_path", sp)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path='" + sp + "'"
}

func seedOutboxKind(t *testing.T, ctx context.Context, store *kernel.PGStore) string {
	t.Helper()
	kindID := "api.outbox.Node"
	if err := store.ApplyKindDDL(ctx, kernel.KindDDLPlan{
		PackID:         "api.outbox",
		KindName:       "Node",
		KindID:         kindID,
		SchemaBundleID: "bndl_0000000000000000",
		StorageEpoch:   1,
		SpecTable:      kernel.BuildIdentifier("kind_", "api.outbox\x00Node", "api_outbox_node", "_e1_spec"),
		ObsTable:       kernel.BuildIdentifier("kind_", "api.outbox\x00Node", "api_outbox_node", "_e1_obs"),
		SpecColumns: []kernel.ColumnDef{
			{Name: "hostname", SQLType: "text"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}
	return kindID
}

func commitMainNode(t *testing.T, ctx context.Context, store *kernel.PGStore, kindID, entityID, host, reqID string) kernel.CommitReceipt {
	t.Helper()
	rec, err := store.CommitMutation(ctx, kernel.MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_outbox",
		PrincipalType:   "human",
		CausalRequestID: reqID,
		Entities: []kernel.EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entityID,
			Plane:    "intended",
			Fields:   map[string]any{"hostname": host},
		}},
	})
	if err != nil {
		t.Fatalf("CommitMutation(%s): %v", reqID, err)
	}
	if rec.OutboxSeq == nil {
		t.Fatalf("expected non-nil outbox_seq on main commit %s", reqID)
	}
	return rec
}

func waitForDelivered(t *testing.T, sink *recordingSink, want int, timeout time.Duration) []kernel.OutboxEvent {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		evs, _ := sink.snapshot()
		if len(evs) >= want {
			return evs
		}
		select {
		case <-sink.notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %d delivered outbox events, got %d", want, len(evs))
		}
	}
}

func TestPG_OutboxPoller_OrderRetryAndFallback(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	t.Cleanup(func() {
		store.Close()
		_ = kernel.DropTempSchema(context.Background(), ts)
	})
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	kindID := seedOutboxKind(t, ctx, store)
	r1 := commitMainNode(t, ctx, store, kindID, "00000000-0000-7000-8000-000000000011", "node-1", "req-1")
	r2 := commitMainNode(t, ctx, store, kindID, "00000000-0000-7000-8000-000000000012", "node-2", "req-2")
	r3 := commitMainNode(t, ctx, store, kindID, "00000000-0000-7000-8000-000000000013", "node-3", "req-3")

	initial, _, err := store.PollOutbox(ctx, "", 10)
	if err != nil || len(initial) != 3 {
		t.Fatalf("expected 3 initial events, got %d (err=%v)", len(initial), err)
	}

	sink := newRecordingSink()
	sink.failEventID = initial[1].EventID
	sink.failRemain = 2

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	poller := NewOutboxPoller(store, sink, logger)

	pollCtx, pollCancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- poller.Run(pollCtx)
	}()

	got := waitForDelivered(t, sink, 3, 10*time.Second)
	pollCancel()
	if err := <-done; err != nil {
		t.Fatalf("OutboxPoller.Run returned error: %v", err)
	}

	wantSeqs := []int64{*r1.OutboxSeq, *r2.OutboxSeq, *r3.OutboxSeq}
	for i, want := range wantSeqs {
		if got[i].OutboxSeq == nil || *got[i].OutboxSeq != want {
			t.Fatalf("event %d outbox_seq = %v, want %d", i, got[i].OutboxSeq, want)
		}
	}
	_, attempts := sink.snapshot()
	if attempts[initial[0].EventID] != 1 {
		t.Fatalf("event 1 delivered %d times, want 1 (must not duplicate on event 2 retry)", attempts[initial[0].EventID])
	}
	if attempts[initial[1].EventID] != 3 {
		t.Fatalf("event 2 attempts = %d, want 3 (2 failures + 1 success)", attempts[initial[1].EventID])
	}
	if attempts[initial[2].EventID] != 1 {
		t.Fatalf("event 3 attempts = %d, want 1", attempts[initial[2].EventID])
	}
	if strings.Contains(logBuf.String(), "team/prod/token") {
		t.Fatalf("poller log leaked secret_ref: %s", logBuf.String())
	}

	// Fallback poll test: ListenOutbox emits no signals, yet jittered 250ms poll delivers.
	fbSink := newRecordingSink()
	fbPoller := NewOutboxPoller(silentListenStore{KernelStore: store}, fbSink, logger)
	fbCtx, fbCancel := context.WithCancel(ctx)
	fbDone := make(chan error, 1)
	go func() {
		fbDone <- fbPoller.Run(fbCtx)
	}()
	_ = waitForDelivered(t, fbSink, 3, 5*time.Second)
	r4 := commitMainNode(t, ctx, store, kindID, "00000000-0000-7000-8000-000000000014", "node-4", "req-4")
	gotFB := waitForDelivered(t, fbSink, 4, 5*time.Second)
	fbCancel()
	if err := <-fbDone; err != nil {
		t.Fatalf("fallback OutboxPoller.Run returned error: %v", err)
	}
	if gotFB[3].OutboxSeq == nil || *gotFB[3].OutboxSeq != *r4.OutboxSeq {
		t.Fatalf("fallback delivered seq %v, want %d", gotFB[3].OutboxSeq, *r4.OutboxSeq)
	}
}

func TestPG_RunServe_ExtraHandlersReadyShutdownAndDSNRedaction(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tempStore, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	tempStore.Close()
	t.Cleanup(func() {
		_ = kernel.DropTempSchema(context.Background(), ts)
	})

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}

	// Conflicting /v1/ extra handler and nil handler must be rejected before opening DB.
	for name, extra := range map[string]map[string]http.Handler{
		"v1 conflict":     {"/v1/extra": http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})},
		"method conflict": {"GET /v1/kinds": http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})},
		"empty pattern":   {"": http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})},
		"nil handler":     {"/mcp": nil},
	} {
		if err := RunServe(ctx, ServeConfig{DSN: dsn, Verifier: verifier, ExtraHandlers: extra}); err == nil {
			t.Fatalf("expected error for %s", name)
		}
	}

	// Verify credential redaction on unreachable URL DSN error.
	badDSN := "postgres://marrow_user:superSecretPW99!@127.0.0.1:1/marrow?sslmode=disable"
	if err := RunServe(ctx, ServeConfig{DSN: badDSN, Verifier: verifier}); err == nil || strings.Contains(err.Error(), "superSecretPW99") {
		t.Fatalf("expected redacted error for unreachable DSN, got: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	readyCh := make(chan string, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	done := make(chan error, 1)

	scopedDSN := testDSNWithSearchPath(t, ts.DSN, ts.Name)
	go func() {
		done <- RunServe(srvCtx, ServeConfig{
			DSN:      scopedDSN,
			Addr:     "127.0.0.1:0",
			Verifier: verifier,
			ExtraHandlers: map[string]http.Handler{
				"/mcp": http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte("mcp-ok"))
				}),
			},
			GCInterval: 0,
			Logger:     logger,
			OnReady: func(addr string) {
				readyCh <- addr
			},
		})
	}()

	var listenAddr string
	select {
	case listenAddr = <-readyCh:
	case err := <-done:
		t.Fatalf("RunServe exited before ready: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for RunServe OnReady")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + listenAddr + "/mcp")
	if err != nil {
		t.Fatalf("GET /mcp failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /mcp status = %d, want 200", resp.StatusCode)
	}

	unauthResp, err := client.Get("http://" + listenAddr + "/v1/kinds")
	if err != nil {
		t.Fatalf("GET /v1/kinds unauth failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/kinds unauth status = %d, want 401", unauthResp.StatusCode)
	}

	now := time.Now().UTC().Truncate(time.Second)
	payload, err := json.Marshal(auth.Capability{
		CapVersion:        "1",
		PrincipalID:       "usr_serve",
		PrincipalType:     "human",
		IssuedAt:          now.Add(-time.Second),
		ExpiresAt:         now.Add(5 * time.Minute),
		AllowedNamespaces: []string{"*"},
		AllowedBranches:   []string{"main"},
		AllowedPlanes:     []string{"intended"},
		AllowedOperations: []string{"read"},
		SchemaScopes:      []auth.SchemaScope{{Kind: "*"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := auth.SignToken(priv, []byte(`{"kid":"k1"}`), payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+listenAddr+"/v1/kinds", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	authResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/kinds auth failed: %v", err)
	}
	authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/kinds auth status = %d, want 200", authResp.StatusCode)
	}

	srvCancel()
	if err := <-done; err != nil {
		t.Fatalf("RunServe shutdown error: %v", err)
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "serve_started") || !strings.Contains(logs, "serve_stopped") {
		t.Fatalf("expected serve_started and serve_stopped logs, got: %s", logs)
	}
	if pw := extractDSNPassword(scopedDSN); pw != "" && strings.Contains(logs, pw) {
		t.Fatalf("DSN password leaked into logs: %s", logs)
	}
}

func TestRunServeCLI_ValidationAndKeyringFormats(t *testing.T) {
	dir := t.TempDir()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	pubHex := hex.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)

	writeFile := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	validArray := writeFile("arr.json", fmt.Sprintf(`[{"kid":"k1","public_key":"%s"}]`, pubB64))
	validEnv := writeFile("env.json", fmt.Sprintf(`{"keys":[{"kid":"k1","public_key":"%s"}]}`, pubHex))
	validMap := writeFile("map.json", fmt.Sprintf(`{"k1":"%s"}`, pubB64))

	for _, p := range []string{validArray, validEnv, validMap} {
		keys, err := loadEd25519Keyring(p)
		if err != nil || len(keys) != 1 || keys[0].KID != "k1" {
			t.Fatalf("loadEd25519Keyring(%s) failed: keys=%v err=%v", p, keys, err)
		}
	}

	emptyArr := writeFile("empty_arr.json", `[]`)
	emptyEnv := writeFile("empty_env.json", `{"keys":[]}`)
	badJSON := writeFile("bad.json", `{not-json`)
	privField := writeFile("priv_field.json", fmt.Sprintf(`[{"kid":"k1","public_key":"%s","private_key":"nope"}]`, pubB64))
	privJWK := writeFile("priv_jwk.json", `{"kty":"OKP","crv":"Ed25519","d":"abc"}`)
	privPEM := writeFile("priv_pem.json", "-----BEGIN PRIVATE KEY-----\nxxx\n-----END PRIVATE KEY-----")
	privLen := writeFile("priv_len.json", fmt.Sprintf(`[{"kid":"k1","public_key":"%s"}]`, privB64))

	cases := []struct {
		name string
		args []string
	}{
		{"missing dsn", []string{"--paseto-key", validArray}},
		{"missing paseto-key", []string{"--dsn", "postgres://127.0.0.1:5432/marrow"}},
		{"missing file", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", filepath.Join(dir, "nope.json")}},
		{"empty array", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", emptyArr}},
		{"empty envelope", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", emptyEnv}},
		{"malformed json", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", badJSON}},
		{"private key field", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", privField}},
		{"jwk private key", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", privJWK}},
		{"pem private key", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", privPEM}},
		{"64-byte private key", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", privLen}},
		{"negative gc interval", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", validArray, "--gc-interval", "-1s"}},
		{"positional arg", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", validArray, "extra"}},
		{"bad pubkeys", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", validArray, "--pubkeys", privField}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			if code := RunServeCLI(tc.args, &out, &errBuf); code != 2 {
				t.Fatalf("RunServeCLI(%s) exit=%d want=2 stderr=%s", tc.name, code, errBuf.String())
			}
		})
	}

	var out, errBuf bytes.Buffer
	secretDSN := "postgres://marrow:cliSecretPW88!@127.0.0.1:1/marrow?sslmode=disable"
	if code := RunServeCLI([]string{"--dsn", secretDSN, "--paseto-key", validArray}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 for unreachable DSN, got %d", code)
	}
	if strings.Contains(errBuf.String(), "cliSecretPW88") {
		t.Fatalf("RunServeCLI leaked DSN password to stderr: %s", errBuf.String())
	}

	// Direct redactDSN coverage across URL, query param, KV, and malformed URL DSNs.
	for _, raw := range []string{
		"postgres://alice:pwOne@db.local:5432/marrow?sslmode=disable",
		"postgres://alice@db.local:5432/marrow?password=pwTwo&sslmode=disable",
		"host=127.0.0.1 user=alice password=pwThree dbname=marrow",
		"postgres://alice:pwFour@bad host/marrow",
	} {
		got := redactDSN(raw)
		for _, leak := range []string{"pwOne", "pwTwo", "pwThree", "pwFour"} {
			if strings.Contains(got, leak) {
				t.Fatalf("redactDSN(%q) leaked %q: %q", raw, leak, got)
			}
		}
	}

	// Cursor keyring parsing & CLI validation.
	sec := make([]byte, 32)
	_, _ = rand.Read(sec)
	validCKHex := writeFile("ck_hex.json", fmt.Sprintf(`[{"kid":"ck1","secret_hex":"%s"}]`, hex.EncodeToString(sec)))
	validCKB64 := writeFile("ck_b64.json", fmt.Sprintf(`[{"kid":"ck2","secret_base64":"%s"}]`, base64.StdEncoding.EncodeToString(sec)))
	validCKSec := writeFile("ck_sec.json", fmt.Sprintf(`[{"kid":"ck3","secret":"%s"}]`, hex.EncodeToString(sec)))
	for _, p := range []string{validCKHex, validCKB64, validCKSec} {
		ck, err := loadCursorKeys(p)
		if err != nil || len(ck) != 1 || len(ck[0].Secret) != 32 {
			t.Fatalf("loadCursorKeys(%s) failed: keys=%v err=%v", p, ck, err)
		}
	}
	badCKShort := writeFile("ck_short.json", fmt.Sprintf(`[{"kid":"ck1","secret_hex":"%s"}]`, hex.EncodeToString(sec[:16])))
	badCKEmpty := writeFile("ck_empty.json", `[]`)
	badCKHuge := writeFile("ck_huge.json", string(bytes.Repeat([]byte(" "), maxKeyringBytes+1)))
	badCKBoth := writeFile("ck_both.json", fmt.Sprintf(`[{"kid":"ck1","secret_hex":"%s","secret_base64":"%s"}]`, hex.EncodeToString(sec), base64.StdEncoding.EncodeToString(sec)))
	badCKWin := writeFile("ck_win.json", fmt.Sprintf(`[{"kid":"ck1","secret_hex":"%s","not_before":"2026-02-01T00:00:00Z","not_after":"2026-01-01T00:00:00Z"}]`, hex.EncodeToString(sec)))
	for name, p := range map[string]string{
		"short":  badCKShort,
		"empty":  badCKEmpty,
		"huge":   badCKHuge,
		"both":   badCKBoth,
		"window": badCKWin,
	} {
		if _, err := loadCursorKeys(p); err == nil {
			t.Fatalf("loadCursorKeys(%s) expected error", name)
		}
	}
	var cOut, cErr bytes.Buffer
	if code := RunServeCLI([]string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--paseto-key", validArray, "--cursor-keys", badCKShort}, &cOut, &cErr); code != 2 {
		t.Fatalf("RunServeCLI bad --cursor-keys exit=%d want=2 stderr=%s", code, cErr.String())
	}

	// Missing extensions.lock.yaml on non-empty workspace fails closed before opening PostgreSQL unless --allow-unlocked-workspace is passed.
	unlockedWS := t.TempDir()
	mustWriteFile(t, filepath.Join(unlockedWS, "packs", "dcim", "pack.yaml"), `api_version: marrow.pack/v1
id: cli.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
`)
	out.Reset()
	errBuf.Reset()
	if code := RunServeCLI([]string{"--dsn", secretDSN, "--paseto-key", validArray, "--workspace", unlockedWS}, &out, &errBuf); code != 2 || !strings.Contains(errBuf.String(), "LOCKFILE_MISSING") {
		t.Fatalf("expected LOCKFILE_MISSING exit=2 without --allow-unlocked-workspace, got code=%d stderr=%s", code, errBuf.String())
	}
	if strings.Contains(errBuf.String(), "cliSecretPW88") {
		t.Fatalf("RunServeCLI LOCKFILE_MISSING leaked DSN password: %s", errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := RunServeCLI([]string{"--dsn", secretDSN, "--paseto-key", validArray, "--workspace", unlockedWS, "--allow-unlocked-workspace"}, &out, &errBuf); code != 2 || strings.Contains(errBuf.String(), "LOCKFILE_MISSING") {
		t.Fatalf("expected --allow-unlocked-workspace to pass lockfile guard, got code=%d stderr=%s", code, errBuf.String())
	}
}

func TestPG_RunServe_WorkspaceDDLGuardrailLockfileAndEmbeddedOnly(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tempStore, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	tempStore.Close()
	t.Cleanup(func() {
		_ = kernel.DropTempSchema(context.Background(), ts)
	})
	scopedDSN := testDSNWithSearchPath(t, ts.DSN, ts.Name)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := auth.NewVerifier([]auth.KeyEntry{{KID: "k1", PublicKey: pub}})
	if err != nil {
		t.Fatal(err)
	}

	wsDir := t.TempDir()
	noSys := filepath.Join(t.TempDir(), "no-sys")
	packFile := filepath.Join(wsDir, "packs", "dcim", "pack.yaml")
	mustWriteFile(t, packFile, `api_version: marrow.pack/v1
id: srv.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
`)

	// 0. Non-empty workspace without extensions.lock.yaml fails closed with LOCKFILE_MISSING by default,
	// while an empty workspace without extensions.lock.yaml is allowed cleanly.
	err = RunServe(ctx, ServeConfig{
		DSN:          scopedDSN,
		Addr:         "127.0.0.1:0",
		Verifier:     verifier,
		WorkspaceDir: wsDir,
		SystemDir:    noSys,
		GCInterval:   0,
	})
	if err == nil || !strings.Contains(err.Error(), "LOCKFILE_MISSING") {
		t.Fatalf("expected LOCKFILE_MISSING on unlocked non-empty workspace, got: %v", err)
	}
	if pw := extractDSNPassword(scopedDSN); pw != "" && strings.Contains(err.Error(), pw) {
		t.Fatalf("LOCKFILE_MISSING leaked DSN password: %v", err)
	}

	emptyWS := t.TempDir()
	emptyCtx, emptyCancel := context.WithCancel(ctx)
	emptyReady := make(chan string, 1)
	emptyDone := make(chan error, 1)
	go func() {
		emptyDone <- RunServe(emptyCtx, ServeConfig{
			DSN:          scopedDSN,
			Addr:         "127.0.0.1:0",
			Verifier:     verifier,
			WorkspaceDir: emptyWS,
			SystemDir:    noSys,
			GCInterval:   0,
			OnReady:      func(a string) { emptyReady <- a },
		})
	}()
	select {
	case <-emptyReady:
	case err := <-emptyDone:
		t.Fatalf("RunServe on empty workspace without lockfile failed: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for RunServe on empty workspace")
	}
	emptyCancel()
	if err := <-emptyDone; err != nil {
		t.Fatalf("shutdown empty workspace: %v", err)
	}

	// 1. Unapplied workspace pack with AllowUnlockedWorkspace: true (without SyncDDL) fails fast with WORKSPACE_DDL_UNAPPLIED and zero DSN leak.
	err = RunServe(ctx, ServeConfig{
		DSN:                    scopedDSN,
		Addr:                   "127.0.0.1:0",
		Verifier:               verifier,
		WorkspaceDir:           wsDir,
		AllowUnlockedWorkspace: true,
		SystemDir:              noSys,
		GCInterval:             0,
	})
	if err == nil || !strings.Contains(err.Error(), "WORKSPACE_DDL_UNAPPLIED") {
		t.Fatalf("expected WORKSPACE_DDL_UNAPPLIED error, got: %v", err)
	}
	if pw := extractDSNPassword(scopedDSN); pw != "" && strings.Contains(err.Error(), pw) {
		t.Fatalf("WORKSPACE_DDL_UNAPPLIED leaked DSN password: %v", err)
	}

	// 2. Embedded/system-only mode (WorkspaceDir == "") skips lockfile lookup cleanly and still enforces WORKSPACE_DDL_UNAPPLIED.
	sysOnly := t.TempDir()
	mustWriteFile(t, filepath.Join(sysOnly, "packs", "sys", "pack.yaml"), `api_version: marrow.pack/v1
id: srv.sys
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Region
    fields:
      code: { type: string, plane: intended, required: true }
`)
	if err := RunServe(ctx, ServeConfig{
		DSN:        scopedDSN,
		Addr:       "127.0.0.1:0",
		Verifier:   verifier,
		SystemDir:  sysOnly,
		GCInterval: 0,
	}); err == nil || !strings.Contains(err.Error(), "WORKSPACE_DDL_UNAPPLIED") {
		t.Fatalf("expected WORKSPACE_DDL_UNAPPLIED when WorkspaceDir==\"\", got: %v", err)
	}

	// 3. AllowUnlockedWorkspace: true + SyncDDL: true applies additive workspace DDL; writing extensions.lock.yaml then boots cleanly with AllowUnlockedWorkspace: false!
	srvCtx1, srvCancel1 := context.WithCancel(ctx)
	ready1 := make(chan string, 1)
	done1 := make(chan error, 1)
	go func() {
		done1 <- RunServe(srvCtx1, ServeConfig{
			DSN:                    scopedDSN,
			Addr:                   "127.0.0.1:0",
			Verifier:               verifier,
			WorkspaceDir:           wsDir,
			AllowUnlockedWorkspace: true,
			SystemDir:              noSys,
			SyncDDL:                true,
			GCInterval:             0,
			OnReady:                func(a string) { ready1 <- a },
		})
	}()
	select {
	case <-ready1:
	case err := <-done1:
		t.Fatalf("RunServe(AllowUnlockedWorkspace=true, SyncDDL=true) failed: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for RunServe(SyncDDL=true)")
	}
	srvCancel1()
	if err := <-done1; err != nil {
		t.Fatalf("shutdown 1: %v", err)
	}

	lockPath := filepath.Join(wsDir, "extensions.lock.yaml")
	resolvedBundle, rDiags, err := schema.ResolveWorkspaceBundle(wsDir, noSys, nil)
	if err != nil || len(rDiags) != 0 {
		t.Fatalf("ResolveWorkspaceBundle for lockfile failed: err=%v diags=%+v", err, rDiags)
	}
	lf, lDiags, err := schema.PlanWorkspaceLockfile(resolvedBundle, lockPath, schema.SyncLockfileOptions{})
	if err != nil || len(lDiags) != 0 {
		t.Fatalf("PlanWorkspaceLockfile failed: err=%v diags=%+v", err, lDiags)
	}
	if err := schema.WriteWorkspaceLockfile(lockPath, lf); err != nil {
		t.Fatalf("WriteWorkspaceLockfile failed: %v", err)
	}

	srvCtx2, srvCancel2 := context.WithCancel(ctx)
	ready2 := make(chan string, 1)
	done2 := make(chan error, 1)
	go func() {
		done2 <- RunServe(srvCtx2, ServeConfig{
			DSN:          scopedDSN,
			Addr:         "127.0.0.1:0",
			Verifier:     verifier,
			WorkspaceDir: wsDir,
			SystemDir:    noSys,
			SyncDDL:      false,
			GCInterval:   0,
			OnReady:      func(a string) { ready2 <- a },
		})
	}()
	select {
	case <-ready2:
	case err := <-done2:
		t.Fatalf("RunServe(SyncDDL=false with valid lockfile) failed: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for RunServe(SyncDDL=false)")
	}
	srvCancel2()
	if err := <-done2; err != nil {
		t.Fatalf("shutdown 2: %v", err)
	}

	// 4. Tampered extensions.lock.yaml blocks RunServe before opening TCP listener.
	mustWriteFile(t, filepath.Join(wsDir, "extensions.lock.yaml"), "api_version: marrow.lock/v1\nextensions:\n  - id: srv.dcim\n    kind: pack\n    version: 1.0.0\n    execution_tier: declarative\n    bundle_digest: sha256:0000000000000000000000000000000000000000000000000000000000000000\n")
	if err := RunServe(ctx, ServeConfig{
		DSN:          scopedDSN,
		Addr:         "127.0.0.1:0",
		Verifier:     verifier,
		WorkspaceDir: wsDir,
		SystemDir:    noSys,
		SyncDDL:      true,
		GCInterval:   0,
	}); err == nil || !strings.Contains(err.Error(), "LOCKFILE_DIGEST_MISMATCH") {
		t.Fatalf("expected LOCKFILE_DIGEST_MISMATCH from RunServe, got: %v", err)
	}
}
