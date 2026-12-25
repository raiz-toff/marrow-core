package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/api"
	"github.com/marrow-nsot/marrow/internal/auth"
	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/mcp"
	"github.com/marrow-nsot/marrow/pkg/reconciler"
)

var uuidV5Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-8[0-9a-f]{3}-[0-9a-f]{12}$`)

func TestDeterministicEntityID_RFC9562AndStability(t *testing.T) {
	id1 := DeterministicEntityID("device", 100)
	id2 := DeterministicEntityID("device", 100)
	if id1 != id2 {
		t.Fatalf("DeterministicEntityID not stable: %q != %q", id1, id2)
	}
	if !uuidV5Pattern.MatchString(id1) {
		t.Fatalf("DeterministicEntityID(%q) does not match v5 8xxx pattern", id1)
	}
	ruID := DeterministicEntityID("rack_unit", 100)
	otherDevID := DeterministicEntityID("device", 101)
	if id1 == ruID || id1 == otherDevID || ruID == otherDevID {
		t.Fatalf("unexpected collision across models or IDs: dev100=%s ru100=%s dev101=%s", id1, ruID, otherDevID)
	}
}

func TestMapNetBoxObjects_AllSevenKinds(t *testing.T) {
	sites, err := MapNetBoxObject("dcim.site", "update", map[string]any{
		"id":       1,
		"slug":     "iad4",
		"region":   map[string]any{"slug": "us-east"},
		"facility": "IAD4",
		"status":   map[string]any{"value": "active"},
	})
	if err != nil || len(sites) != 1 || sites[0].KindID != kindSite || sites[0].Fields["facility_code"] != "IAD4" {
		t.Fatalf("unexpected site mapping: err=%v ents=%+v", err, sites)
	}

	racks, err := MapNetBoxObject("rack", "update", map[string]any{
		"id":                 10,
		"site":               map[string]any{"id": 1},
		"name":               "R01",
		"u_height":           42,
		"power_budget_watts": 14000,
		"measured_watts":     3200,
	})
	if err != nil || len(racks) != 2 || racks[0].Plane != "intended" || racks[1].Plane != "observed" || racks[1].Fields["measured_watts"] != 3200 {
		t.Fatalf("unexpected rack mapping: err=%v ents=%+v", err, racks)
	}

	devs, err := MapNetBoxObject("dcim.device", "update", map[string]any{
		"id":              100,
		"rack":            map[string]any{"id": 10},
		"name":            "spine-iad4",
		"role":            map[string]any{"slug": "spine"},
		"status":          map[string]any{"value": "active"},
		"position":        10,
		"face":            map[string]any{"value": "front"},
		"u_height":        2,
		"allocated_watts": 800,
		"serial":          "SN-100",
		"oper_status":     "up",
	})
	if err != nil || len(devs) != 3 {
		t.Fatalf("expected Device Intended + Observed + RackUnitAllocation (3 mutations), got err=%v ents=%+v", err, devs)
	}
	if devs[2].KindID != kindRackUnitAllocation || devs[2].EntityID != DeterministicEntityID("rack_unit", 100) || devs[2].Fields["u_span"] != "[10,12)" {
		t.Fatalf("unexpected RackUnitAllocation mapping: %+v", devs[2])
	}

	ifaces, err := MapNetBoxObject("dcim.interface", "update", map[string]any{
		"id":           1000,
		"device":       map[string]any{"id": 100},
		"name":         "et-0/0/1",
		"speed_kbps":   100000000,
		"mtu":          9000,
		"enabled":      true,
		"oper_up":      true,
		"observed_mtu": 1500,
	})
	if err != nil || len(ifaces) != 2 || ifaces[0].Fields["speed_mbps"] != 100000 || ifaces[0].Fields["mtu"] != 9000 || ifaces[1].Fields["mtu"] != 1500 {
		t.Fatalf("unexpected interface mapping: err=%v ents=%+v", err, ifaces)
	}

	vrfs, err := MapNetBoxObject("ipam.vrf", "update", map[string]any{
		"id":             300,
		"name":           "prod",
		"rd":             "65000:100",
		"enforce_unique": true,
		"description":    "Production VRF",
	})
	if err != nil || len(vrfs) != 1 || vrfs[0].KindID != kindVRF || vrfs[0].Fields["rd"] != "65000:100" {
		t.Fatalf("unexpected vrf mapping: err=%v ents=%+v", err, vrfs)
	}

	pfxs, err := MapNetBoxObject("ipam.prefix", "update", map[string]any{
		"id":          400,
		"vrf":         map[string]any{"id": 300},
		"site":        map[string]any{"id": 1},
		"prefix":      "10.40.0.0/16",
		"role":        map[string]any{"slug": "container"},
		"status":      map[string]any{"value": "active"},
		"description": "IAD4 summary",
	})
	if err != nil || len(pfxs) != 1 || pfxs[0].Fields["role"] != "container" || pfxs[0].Fields["site_id"] != DeterministicEntityID("site", 1) {
		t.Fatalf("unexpected prefix mapping: err=%v ents=%+v", err, pfxs)
	}

	ips, err := MapNetBoxObject("ipam.ipaddress", "update", map[string]any{
		"id":                 500,
		"vrf":                map[string]any{"id": 300},
		"assigned_object_id": 1000,
		"address":            "10.40.1.1/31",
		"status":             map[string]any{"value": "active"},
		"arp_mac":            "00:1c:73:00:00:01",
	})
	if err != nil || len(ips) != 2 || ips[0].Fields["interface_id"] != DeterministicEntityID("interface", 1000) || ips[1].Fields["arp_mac"] != "00:1c:73:00:00:01" {
		t.Fatalf("unexpected ipaddress mapping: err=%v ents=%+v", err, ips)
	}
}

func TestWebhookHandler_HMACSHA512Verification(t *testing.T) {
	mc, err := reconciler.NewClient(reconciler.ClientConfig{
		BaseURL: "http://127.0.0.1:1",
		Tokens:  reconciler.NewStaticTokenSource("v4.public.stub"),
	})
	if err != nil {
		t.Fatal(err)
	}
	syncer, err := NewNetBoxShadowSyncer(SyncerConfig{
		Marrow: mc,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("wh-shared-secret-test")
	wh, err := NewWebhookHandler(syncer, secret, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"event":"updated","model":"dcim.site","data":{"id":1,"slug":"iad4"}}`)

	// Missing signature -> 401.
	reqMissing := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
	recMissing := httptest.NewRecorder()
	wh.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on missing signature, got %d %s", recMissing.Code, recMissing.Body.String())
	}

	// Wrong secret -> 401.
	reqBad := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
	reqBad.Header.Set("X-Hook-Signature", SignNetBoxWebhook([]byte("wrong-secret"), body))
	recBad := httptest.NewRecorder()
	wh.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong signature, got %d %s", recBad.Code, recBad.Body.String())
	}

	// Oversized body (> 1 MiB) -> 413.
	huge := bytes.Repeat([]byte("a"), maxWebhookBodyBytes+64)
	reqHuge := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(huge))
	reqHuge.Header.Set("X-Hook-Signature", SignNetBoxWebhook(secret, huge))
	recHuge := httptest.NewRecorder()
	wh.ServeHTTP(recHuge, reqHuge)
	if recHuge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on >1MiB webhook payload, got %d %s", recHuge.Code, recHuge.Body.String())
	}
}

func TestOffline_ShadowSyncer_207DeadLetterAndCutoverOutbox(t *testing.T) {
	ctx := context.Background()
	spineIAD4 := DeterministicEntityID("device", 100)

	var (
		mu             sync.Mutex
		ingestCalls    int
		lastEntities   []reconciler.IngestEntity
		lastIdemHeader string
		rejectIAD4Host bool
	)

	stubMarrow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/ingest" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req reconciler.IngestRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		ingestCalls++
		lastEntities = req.Entities
		lastIdemHeader = r.Header.Get("Idempotency-Key")
		shouldReject := rejectIAD4Host
		mu.Unlock()

		if shouldReject {
			for _, ent := range req.Entities {
				if ent.EntityID == spineIAD4 && ent.Plane == "intended" {
					if _, hasHost := ent.Fields["hostname"]; hasHost {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusMultiStatus)
						_ = json.NewEncoder(w).Encode(map[string]any{
							"branch_id":    0,
							"snapshot_seq": 2,
							"snapshot_id":  "0@2",
							"rejected": []map[string]any{{
								"entity_id": spineIAD4,
								"kind_id":   kindDevice,
								"plane":     "intended",
								"field":     "hostname",
								"code":      "FIELD_OWNER_VIOLATION",
								"owner":     "@marrow",
								"message":   "Field owned by @marrow.",
								"retryable": false,
							}},
						})
						return
					}
				}
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"branch_id":    0,
			"snapshot_seq": 3,
			"snapshot_id":  "0@3",
		})
	}))
	defer stubMarrow.Close()

	inv := &mockNetBoxInventory{iadHostname: "spine-iad4", iadSerial: "SN-IAD4-001"}
	nbSrv := newMockNetBoxServer(t, inv)

	mc, err := reconciler.NewClient(reconciler.ClientConfig{
		BaseURL: stubMarrow.URL,
		Tokens:  reconciler.NewStaticTokenSource("v4.public.offline"),
	})
	if err != nil {
		t.Fatal(err)
	}
	syncer, err := NewNetBoxShadowSyncer(SyncerConfig{
		Marrow:      mc,
		NetBoxURL:   nbSrv.URL,
		NetBoxToken: "nb-offline",
		PrincipalID: "rcn_netbox",
		Logger:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate 207 partial rejection on spine-iad4 hostname.
	mu.Lock()
	rejectIAD4Host = true
	mu.Unlock()

	rec1, err := syncer.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll 1: %v", err)
	}
	if rec1.HTTPStatus != http.StatusMultiStatus || !rec1.Partial || syncer.DeadLetteredCount() != 1 {
		t.Fatalf("expected 207 partial with 1 dead-lettered field, got rec=%+v count=%d", rec1, syncer.DeadLetteredCount())
	}

	// Next SyncAll omits cut-over hostname while still sending spine-iad4's remaining Intended + Observed mutations -> 200 OK!
	rec2, err := syncer.SyncAll(ctx)
	if err != nil {
		t.Fatalf("SyncAll 2: %v", err)
	}
	if rec2.HTTPStatus != http.StatusOK || rec2.Partial {
		t.Fatalf("expected 200 non-partial after dead-lettering hostname, got %+v", rec2)
	}

	mu.Lock()
	entsSnapshot := lastEntities
	mu.Unlock()
	sawIAD4Observed := false
	for _, ent := range entsSnapshot {
		if ent.EntityID == spineIAD4 && ent.Plane == "intended" {
			if _, hasHost := ent.Fields["hostname"]; hasHost {
				t.Fatalf("cut-over hostname should have been stripped from Intended mutation: %+v", ent)
			}
		}
		if ent.EntityID == spineIAD4 && ent.Plane == "observed" {
			sawIAD4Observed = true
		}
	}
	if !sawIAD4Observed {
		t.Fatalf("expected Observed telemetry mutation to still be sent for cut-over entity")
	}

	// Verify whole-entity / whole-kind ownership.cutover outbox event strips all Intended fields while keeping Observed telemetry.
	if err := syncer.HandleOutboxEvent(ctx, reconciler.OutboxEvent{
		EventType: "ownership.cutover",
		Payload: map[string]any{
			"plane":          "intended",
			"kind_id":        kindDevice,
			"from_principal": "rcn_netbox",
			"to_principal":   "@marrow",
			"entity_ids":     []any{spineIAD4},
		},
	}); err != nil {
		t.Fatalf("HandleOutboxEvent: %v", err)
	}

	whSecret := []byte("offline-wh-secret")
	wh, err := NewWebhookHandler(syncer, whSecret, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	whBody, _ := json.Marshal(map[string]any{
		"event": "updated",
		"model": "dcim.device",
		"data": map[string]any{
			"id": 100, "rack": map[string]any{"id": 10}, "name": "stale-host",
			"role": "spine", "status": "active", "serial": "SN-IAD4-2000", "oper_status": "up",
		},
	})
	whReq := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(whBody))
	whReq.Header.Set("X-Hook-Delivery", "deliv-offline-99")
	whReq.Header.Set("X-Hook-Signature", SignNetBoxWebhook(whSecret, whBody))
	whRec := httptest.NewRecorder()
	wh.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusOK {
		t.Fatalf("expected 200 webhook after full-entity cutover, got %d %s", whRec.Code, whRec.Body.String())
	}
	mu.Lock()
	gotIdem := lastIdemHeader
	finalEnts := lastEntities
	mu.Unlock()
	if gotIdem != "netbox:wh:deliv-offline-99" {
		t.Fatalf("expected Idempotency-Key netbox:wh:deliv-offline-99, got %q", gotIdem)
	}
	if len(finalEnts) != 1 || finalEnts[0].Plane != "observed" || finalEnts[0].Fields["serial_number"] != "SN-IAD4-2000" {
		t.Fatalf("expected only Observed mutation sent after full Intended cutover, got %+v", finalEnts)
	}
}

type mockNetBoxInventory struct {
	mu          sync.Mutex
	iadHostname string
	iadSerial   string
}

func newMockNetBoxServer(t *testing.T, inv *mockNetBoxInventory) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	writePage := func(w http.ResponseWriter, next string, results []map[string]any) {
		var nextPtr any
		if next != "" {
			nextPtr = next
		}
		raw, _ := json.Marshal(map[string]any{
			"count":   len(results),
			"next":    nextPtr,
			"results": results,
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}

	mux.HandleFunc("/api/dcim/sites/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			writePage(w, "", []map[string]any{
				{"id": 2, "slug": "ord2", "region": map[string]any{"slug": "us-central"}, "facility": "ORD2", "status": map[string]any{"value": "active"}},
			})
			return
		}
		writePage(w, "/api/dcim/sites/?page=2", []map[string]any{
			{"id": 1, "slug": "iad4", "region": map[string]any{"slug": "us-east"}, "facility": "IAD4", "status": map[string]any{"value": "active"}},
		})
	})
	mux.HandleFunc("/api/dcim/racks/", func(w http.ResponseWriter, _ *http.Request) {
		writePage(w, "", []map[string]any{
			{"id": 10, "site": map[string]any{"id": 1}, "name": "R01", "u_height": 42, "power_budget_watts": 12000, "measured_watts": 3100},
			{"id": 20, "site": map[string]any{"id": 2}, "name": "R01", "u_height": 42, "power_budget_watts": 12000, "measured_watts": 2900},
		})
	})
	mux.HandleFunc("/api/dcim/devices/", func(w http.ResponseWriter, _ *http.Request) {
		inv.mu.Lock()
		iadHost := inv.iadHostname
		iadSer := inv.iadSerial
		inv.mu.Unlock()
		writePage(w, "", []map[string]any{
			{
				"id": 100, "rack": map[string]any{"id": 10}, "name": iadHost,
				"role": map[string]any{"slug": "spine"}, "status": map[string]any{"value": "active"},
				"position": 1, "face": map[string]any{"value": "front"}, "u_height": 2,
				"allocated_watts": 800, "serial": iadSer, "oper_status": "up",
			},
			{
				"id": 200, "rack": map[string]any{"id": 20}, "name": "spine-ord2",
				"role": map[string]any{"slug": "spine"}, "status": map[string]any{"value": "active"},
				"position": 1, "face": map[string]any{"value": "front"}, "u_height": 2,
				"allocated_watts": 800, "serial": "SN-ORD2-001", "oper_status": "up",
			},
		})
	})
	mux.HandleFunc("/api/dcim/interfaces/", func(w http.ResponseWriter, _ *http.Request) {
		writePage(w, "", []map[string]any{
			{"id": 1000, "device": map[string]any{"id": 100}, "name": "et-0/0/1", "speed_mbps": 100000, "mtu": 9000, "enabled": true, "oper_up": true, "observed_mtu": 9000},
			{"id": 2000, "device": map[string]any{"id": 200}, "name": "et-0/0/1", "speed_mbps": 100000, "mtu": 9000, "enabled": true, "oper_up": true, "observed_mtu": 9000},
		})
	})
	mux.HandleFunc("/api/ipam/vrfs/", func(w http.ResponseWriter, _ *http.Request) {
		writePage(w, "", []map[string]any{
			{"id": 300, "name": "prod", "rd": "65000:100", "enforce_unique": true, "description": "Production routing table"},
		})
	})
	mux.HandleFunc("/api/ipam/prefixes/", func(w http.ResponseWriter, _ *http.Request) {
		writePage(w, "", []map[string]any{
			{"id": 400, "vrf": map[string]any{"id": 300}, "site": map[string]any{"id": 1}, "prefix": "10.40.0.0/16", "role": map[string]any{"slug": "container"}, "status": map[string]any{"value": "active"}},
			{"id": 401, "vrf": map[string]any{"id": 300}, "site": map[string]any{"id": 1}, "prefix": "10.40.1.0/24", "role": map[string]any{"slug": "leaf"}, "status": map[string]any{"value": "active"}},
			{"id": 402, "vrf": map[string]any{"id": 300}, "site": map[string]any{"id": 2}, "prefix": "10.50.0.0/16", "role": map[string]any{"slug": "container"}, "status": map[string]any{"value": "active"}},
		})
	})
	mux.HandleFunc("/api/ipam/ip-addresses/", func(w http.ResponseWriter, _ *http.Request) {
		writePage(w, "", []map[string]any{
			{"id": 500, "vrf": map[string]any{"id": 300}, "assigned_object_id": 1000, "address": "10.40.1.1/31", "status": map[string]any{"value": "active"}, "arp_mac": "00:1c:73:aa:bb:01"},
		})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func scopedTestDSN(t *testing.T, dsn, schemaName string) string {
	t.Helper()
	qSchema, err := kernel.QuoteIdentifier(schemaName)
	if err != nil {
		t.Fatalf("QuoteIdentifier(%q): %v", schemaName, err)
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

func TestPG_NetBoxShadowSync_WebhookAndPerSiteOwnershipCutover(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. Boot Marrow RunServe against ../../examples/reference on an isolated PG 18 schema + mock NetBox v4 server.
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
	mint := func(c auth.Capability) string {
		t.Helper()
		now := time.Now().UTC().Truncate(time.Second)
		c.CapVersion = "1"
		c.IssuedAt = now.Add(-time.Second)
		c.ExpiresAt = now.Add(10 * time.Minute)
		if len(c.AllowedNamespaces) == 0 {
			c.AllowedNamespaces = []string{"*"}
		}
		if len(c.SchemaScopes) == 0 {
			c.SchemaScopes = []auth.SchemaScope{{Kind: "*"}}
		}
		raw, mErr := json.Marshal(c)
		if mErr != nil {
			t.Fatal(mErr)
		}
		tok, sErr := auth.SignToken(priv, []byte(`{"kid":"k1"}`), raw, nil)
		if sErr != nil {
			t.Fatal(sErr)
		}
		return tok
	}

	recTok := mint(auth.Capability{
		TokenID:           "cap_rcn_netbox",
		PrincipalID:       "rcn_netbox",
		PrincipalType:     "reconciler",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
	})
	humanTok := mint(auth.Capability{
		TokenID:           "cap_usr_ops",
		PrincipalID:       "usr_ops",
		PrincipalType:     "human",
		AllowedBranches:   []string{"*"},
		AllowedPlanes:     []string{"intended", "observed"},
		AllowedOperations: []string{"*"},
	})

	var logBuf bytes.Buffer
	readyCh := make(chan string, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- api.RunServe(srvCtx, api.ServeConfig{
			DSN:                    scopedTestDSN(t, ts.DSN, ts.Name),
			Addr:                   "127.0.0.1:0",
			Verifier:               verifier,
			WorkspaceDir:           filepath.Join("..", "..", "examples", "reference"),
			SystemDir:              filepath.Join(t.TempDir(), "no-sys"),
			AllowUnlockedWorkspace: false,
			SyncDDL:                true,
			OutboxEnable:           true,
			MCPEnable:              true,
			MCPBuilder:             mcp.NewHTTPHandler,
			GCInterval:             0,
			Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
			OnReady:                func(addr string) { readyCh <- addr },
		})
	}()
	t.Cleanup(func() {
		srvCancel()
		<-done
	})

	var marrowAddr string
	select {
	case marrowAddr = <-readyCh:
	case sErr := <-done:
		t.Fatalf("RunServe exited early: %v (logs=%s)", sErr, logBuf.String())
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for RunServe (logs=%s)", logBuf.String())
	}
	marrowURL := "http://" + marrowAddr

	inv := &mockNetBoxInventory{iadHostname: "spine-iad4", iadSerial: "SN-IAD4-001"}
	nbSrv := newMockNetBoxServer(t, inv)

	tokFile := filepath.Join(t.TempDir(), "rcn_netbox.paseto")
	if err := os.WriteFile(tokFile, []byte(recTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recClient, err := reconciler.NewClient(reconciler.ClientConfig{
		BaseURL: marrowURL,
		Tokens:  reconciler.NewFileTokenSource(tokFile),
	})
	if err != nil {
		t.Fatalf("reconciler.NewClient: %v", err)
	}
	syncer, err := NewNetBoxShadowSyncer(SyncerConfig{
		Marrow:      recClient,
		NetBoxURL:   nbSrv.URL,
		NetBoxToken: "nb-test-token",
		PrincipalID: "rcn_netbox",
		Logger:      slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("NewNetBoxShadowSyncer: %v", err)
	}

	whSecret := []byte("netbox-webhook-hmac-secret")
	whHandler, err := NewWebhookHandler(syncer, whSecret, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewWebhookHandler: %v", err)
	}
	whSrv := httptest.NewServer(whHandler)
	t.Cleanup(whSrv.Close)

	httpClient := &http.Client{Timeout: 10 * time.Second}
	doMarrowJSON := func(method, path, tok string, body any) (int, map[string]any) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatal(mErr)
			}
			rdr = bytes.NewReader(b)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, marrowURL+path, rdr)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := httpClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		if len(strings.TrimSpace(string(raw))) > 0 {
			if uErr := json.Unmarshal(raw, &out); uErr != nil {
				t.Fatalf("%s %s non-JSON (%d): %s", method, path, resp.StatusCode, raw)
			}
		}
		return resp.StatusCode, out
	}

	postWebhook := func(deliveryID string, payload map[string]any) (int, reconciler.IngestReceipt) {
		t.Helper()
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			t.Fatal(mErr)
		}
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, whSrv.URL+"/webhook", bytes.NewReader(raw))
		if rErr != nil {
			t.Fatal(rErr)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hook-Delivery", deliveryID)
		req.Header.Set("X-Hook-Signature", SignNetBoxWebhook(whSecret, raw))
		resp, dErr := httpClient.Do(req)
		if dErr != nil {
			t.Fatal(dErr)
		}
		defer resp.Body.Close()
		respBytes, _ := io.ReadAll(resp.Body)
		var rec reconciler.IngestReceipt
		if uErr := json.Unmarshal(respBytes, &rec); uErr != nil {
			t.Fatalf("decode webhook receipt (%d): %v (%s)", resp.StatusCode, uErr, respBytes)
		}
		return resp.StatusCode, rec
	}

	// 2. Initial SyncAll(ctx) as "rcn_netbox" stamps managed_fields="rcn_netbox" across DCIM and IPAM kinds.
	initRec, err := syncer.SyncAll(ctx)
	if err != nil {
		t.Fatalf("initial SyncAll: %v\nserver logs:\n%s", err, logBuf.String())
	}
	if initRec.HTTPStatus != http.StatusOK || initRec.Partial {
		t.Fatalf("expected 200 non-partial SyncAll receipt, got %+v", initRec)
	}

	spineIAD4 := DeterministicEntityID("device", 100)
	spineORD2 := DeterministicEntityID("device", 200)
	ifaceIAD4 := DeterministicEntityID("interface", 1000)

	for _, devID := range []string{spineIAD4, spineORD2} {
		code, ent := doMarrowJSON(http.MethodGet, fmt.Sprintf("/v1/branches/0/entities/%s/%s", kindDevice, devID), humanTok, nil)
		if code != http.StatusOK {
			t.Fatalf("GET device %s got %d %+v", devID, code, ent)
		}
		mf, _ := ent["managed_fields"].(map[string]any)
		if mf["hostname"] != "rcn_netbox" || mf["role"] != "rcn_netbox" || mf["admin_state"] != "rcn_netbox" {
			t.Fatalf("expected device %s managed_fields owned by rcn_netbox, got %+v", devID, mf)
		}
	}

	// 3. Human operator attempting to edit spine-iad4 hostname on a branch fails with 403 FIELD_OWNER_VIOLATION.
	code, b1 := doMarrowJSON(http.MethodPost, "/v1/branches", humanTok, map[string]any{"name": "b/pre-cutover-edit"})
	if code != http.StatusCreated {
		t.Fatalf("create branch b1: %d %+v", code, b1)
	}
	b1ID := int64(b1["BranchID"].(float64))
	code, preEdit := doMarrowJSON(http.MethodPost, fmt.Sprintf("/v1/branches/%d/mutations", b1ID), humanTok, map[string]any{
		"entities": []map[string]any{
			{"op": "update", "kind_id": kindDevice, "entity_id": spineIAD4, "plane": "intended", "fields": map[string]any{"hostname": "spine-iad4-human-blocked"}},
		},
	})
	if code != http.StatusForbidden || preEdit["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected 403 FIELD_OWNER_VIOLATION before cutover, got %d %+v", code, preEdit)
	}

	// 4. Signed HMAC-SHA512 NetBox webhooks update spine-iad4 Observed oper_status + Interface Observed mtu=1500 -> synchronous Drift + idempotent replay.
	whCode1, whRec1 := postWebhook("wh-dev-oper-1", map[string]any{
		"event": "updated",
		"model": "dcim.device",
		"data": map[string]any{
			"id": 100, "rack": map[string]any{"id": 10}, "name": "spine-iad4",
			"role": map[string]any{"slug": "spine"}, "status": map[string]any{"value": "active"},
			"position": 1, "face": map[string]any{"value": "front"}, "u_height": 2,
			"allocated_watts": 800, "serial": "SN-IAD4-001", "oper_status": "degraded",
		},
	})
	if whCode1 != http.StatusOK {
		t.Fatalf("webhook device update got %d %+v", whCode1, whRec1)
	}

	ifacePayload := map[string]any{
		"event": "updated",
		"model": "dcim.interface",
		"data": map[string]any{
			"id": 1000, "device": map[string]any{"id": 100}, "name": "et-0/0/1",
			"speed_mbps": 100000, "mtu": 9000, "enabled": true,
			"oper_up": true, "observed_mtu": 1500,
		},
	}
	whCode2, whRec2 := postWebhook("wh-iface-mtu-drift-1", ifacePayload)
	if whCode2 != http.StatusOK || len(whRec2.DriftIDs) == 0 {
		t.Fatalf("expected 200 webhook with synchronous drift_ids on Interface.mtu, got %d %+v", whCode2, whRec2)
	}

	// Replay the exact same X-Hook-Delivery -> idempotent replay without advancing snapshot_seq.
	whCodeReplay, whRecReplay := postWebhook("wh-iface-mtu-drift-1", ifacePayload)
	if whCodeReplay != http.StatusOK || !whRecReplay.Replayed || whRecReplay.SnapshotID != whRec2.SnapshotID {
		t.Fatalf("expected idempotent webhook replay at %s, got code=%d rec=%+v", whRec2.SnapshotID, whCodeReplay, whRecReplay)
	}

	code, driftResp := doMarrowJSON(http.MethodGet, "/v1/branches/0/drift", humanTok, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/branches/0/drift got %d %+v", code, driftResp)
	}
	foundMTUDrift := false
	for _, rawItem := range driftResp["items"].([]any) {
		it := rawItem.(map[string]any)
		if it["entity_id"] == ifaceIAD4 && it["field_name"] == "mtu" && it["intended_value"] == float64(9000) && it["observed_value"] == float64(1500) {
			foundMTUDrift = true
			break
		}
	}
	if !foundMTUDrift {
		t.Fatalf("expected open synchronous Drift on Interface %s mtu (9000 vs 1500), got %+v", ifaceIAD4, driftResp)
	}

	// 5. Execute per-Entity/per-Site Ownership Cutover on spine-iad4 from "rcn_netbox" to "@marrow", leaving spine-ord2 owned by "rcn_netbox".
	code, cutResp := doMarrowJSON(http.MethodPost, "/v1/ownership/cutover", humanTok, map[string]any{
		"kind_id":        kindDevice,
		"entity_ids":     []string{spineIAD4},
		"from_principal": "rcn_netbox",
		"to_principal":   "@marrow",
		"rationale":      "Cut over IAD4 spine device to Marrow Intended authority",
	})
	if code != http.StatusOK || cutResp["to_principal"] != "@marrow" || cutResp["affected_entities"] != float64(1) {
		t.Fatalf("POST /v1/ownership/cutover failed: %d %+v", code, cutResp)
	}

	// 6. Push stale NetBox Intended hostname + fresh Observed serial_number for spine-iad4 -> 207 Multi-Status!
	whCode207, whRec207 := postWebhook("wh-iad4-post-cutover-207", map[string]any{
		"event": "updated",
		"model": "dcim.device",
		"data": map[string]any{
			"id": 100, "rack": map[string]any{"id": 10}, "name": "spine-iad4-netbox-stale",
			"role": map[string]any{"slug": "spine"}, "status": map[string]any{"value": "active"},
			"allocated_watts": 800, "serial": "SN-IAD4-999", "oper_status": "up",
		},
	})
	if whCode207 != http.StatusMultiStatus || !whRec207.Partial {
		t.Fatalf("expected 207 Multi-Status after spine-iad4 cutover, got code=%d rec=%+v", whCode207, whRec207)
	}
	foundHostnameRej := false
	for _, rej := range whRec207.Rejected {
		if rej.EntityID == spineIAD4 && rej.Field == "hostname" && rej.Code == "FIELD_OWNER_VIOLATION" && rej.Owner == "@marrow" && !rej.Retryable {
			foundHostnameRej = true
		}
	}
	if !foundHostnameRej || syncer.DeadLetteredCount() == 0 || !syncer.IsFieldCutOver(kindDevice, spineIAD4, "hostname") {
		t.Fatalf("expected hostname FIELD_OWNER_VIOLATION (owner=@marrow) dead-lettered, got rec=%+v deadLettered=%d", whRec207, syncer.DeadLetteredCount())
	}

	// Verify Intended hostname stayed "spine-iad4" while Observed serial_number updated to "SN-IAD4-999".
	code, iadAfter207 := doMarrowJSON(http.MethodGet, fmt.Sprintf("/v1/branches/0/entities/%s/%s", kindDevice, spineIAD4), humanTok, nil)
	if code != http.StatusOK {
		t.Fatalf("GET spine-iad4 after 207: %d %+v", code, iadAfter207)
	}
	if iadAfter207["intended"].(map[string]any)["hostname"] != "spine-iad4" || iadAfter207["observed"].(map[string]any)["serial_number"] != "SN-IAD4-999" {
		t.Fatalf("expected intended hostname=spine-iad4 and observed serial_number=SN-IAD4-999, got %+v", iadAfter207)
	}

	// Update mock NetBox inventory with stale hostname + newer serial, and verify subsequent SyncAll skips cut-over Intended fields cleanly (200 OK).
	inv.mu.Lock()
	inv.iadHostname = "spine-iad4-netbox-stale"
	inv.iadSerial = "SN-IAD4-1000"
	inv.mu.Unlock()

	postCutSyncRec, err := syncer.SyncAll(ctx)
	if err != nil {
		t.Fatalf("post-cutover SyncAll: %v", err)
	}
	if postCutSyncRec.HTTPStatus != http.StatusOK || postCutSyncRec.Partial {
		t.Fatalf("expected 200 non-partial SyncAll after dead-lettering cut-over fields, got %+v", postCutSyncRec)
	}
	code, iadAfterSync := doMarrowJSON(http.MethodGet, fmt.Sprintf("/v1/branches/0/entities/%s/%s", kindDevice, spineIAD4), humanTok, nil)
	if code != http.StatusOK || iadAfterSync["intended"].(map[string]any)["hostname"] != "spine-iad4" || iadAfterSync["observed"].(map[string]any)["serial_number"] != "SN-IAD4-1000" {
		t.Fatalf("expected SyncAll to preserve Intended hostname and advance Observed serial_number, got %d %+v", code, iadAfterSync)
	}

	// Also drain /v1/outbox through HandleOutboxEvent to verify outbox ownership.cutover handling.
	outboxPage, err := recClient.PollOutbox(ctx, "", 50)
	if err != nil {
		t.Fatalf("PollOutbox: %v", err)
	}
	sawCutoverOutbox := false
	for _, ev := range outboxPage.Events {
		if ev.EventType == "ownership.cutover" {
			sawCutoverOutbox = true
		}
		if hErr := syncer.HandleOutboxEvent(ctx, ev); hErr != nil {
			t.Fatalf("HandleOutboxEvent(%s): %v", ev.EventType, hErr)
		}
	}
	if !sawCutoverOutbox {
		t.Fatalf("expected ownership.cutover event in /v1/outbox, got %+v", outboxPage.Events)
	}

	// 7. Human operator now edits spine-iad4 hostname on a Marrow Branch and merges to main (200 OK), while spine-ord2 remains protected by "rcn_netbox".
	code, b2 := doMarrowJSON(http.MethodPost, "/v1/branches", humanTok, map[string]any{"name": "b/post-cutover-iad4"})
	if code != http.StatusCreated {
		t.Fatalf("create branch b2: %d %+v", code, b2)
	}
	b2ID := int64(b2["BranchID"].(float64))

	// spine-ord2 is still owned by rcn_netbox -> 403 FIELD_OWNER_VIOLATION.
	code, ord2Blocked := doMarrowJSON(http.MethodPost, fmt.Sprintf("/v1/branches/%d/mutations", b2ID), humanTok, map[string]any{
		"entities": []map[string]any{
			{"op": "update", "kind_id": kindDevice, "entity_id": spineORD2, "plane": "intended", "fields": map[string]any{"hostname": "spine-ord2-human-blocked"}},
		},
	})
	if code != http.StatusForbidden || ord2Blocked["code"] != "FIELD_OWNER_VIOLATION" {
		t.Fatalf("expected spine-ord2 to remain protected by rcn_netbox (403), got %d %+v", code, ord2Blocked)
	}

	// spine-iad4 was cut over to @marrow -> human edit succeeds and merges cleanly to main!
	code, iad4Edit := doMarrowJSON(http.MethodPost, fmt.Sprintf("/v1/branches/%d/mutations", b2ID), humanTok, map[string]any{
		"entities": []map[string]any{
			{"op": "update", "kind_id": kindDevice, "entity_id": spineIAD4, "plane": "intended", "fields": map[string]any{"hostname": "spine-iad4-marrow"}},
		},
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 human branch edit on @marrow spine-iad4, got %d %+v", code, iad4Edit)
	}
	code, mergeResp := doMarrowJSON(http.MethodPost, fmt.Sprintf("/v1/branches/%d/merge", b2ID), humanTok, map[string]any{"target_branch_id": 0})
	if code != http.StatusOK {
		t.Fatalf("expected 200 merge onto main for spine-iad4, got %d %+v", code, mergeResp)
	}
	code, finalIAD4 := doMarrowJSON(http.MethodGet, fmt.Sprintf("/v1/branches/0/entities/%s/%s", kindDevice, spineIAD4), humanTok, nil)
	if code != http.StatusOK || finalIAD4["intended"].(map[string]any)["hostname"] != "spine-iad4-marrow" {
		t.Fatalf("expected merged hostname=spine-iad4-marrow on main, got %d %+v", code, finalIAD4)
	}
}
