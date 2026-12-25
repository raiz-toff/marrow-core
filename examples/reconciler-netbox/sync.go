package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/marrow-nsot/marrow/pkg/reconciler"
)

const (
	defaultPrincipalID  = "rcn_netbox"
	defaultCheckName    = "netbox/shadow-sync"
	defaultMaxBatchSize = 256
	maxNetBoxPageBytes  = 8 << 20
	maxNetBoxPages      = 1000
)

var orderedNetBoxEndpoints = [][2]string{
	{"site", "/api/dcim/sites/"},
	{"rack", "/api/dcim/racks/"},
	{"device", "/api/dcim/devices/"},
	{"interface", "/api/dcim/interfaces/"},
	{"vrf", "/api/ipam/vrfs/"},
	{"prefix", "/api/ipam/prefixes/"},
	{"ipaddress", "/api/ipam/ip-addresses/"},
}

// SyncerConfig configures a NetBoxShadowSyncer brownfield reconciler.
type SyncerConfig struct {
	Marrow          *reconciler.Client
	NetBoxURL       string
	NetBoxToken     string
	HTTPClient      *http.Client
	PrincipalID     string
	MaxBatchSize    int
	CheckName       string
	ProposalCheckFn func(ctx context.Context, proposalID, snapshotID string) (reconciler.CheckReport, error)
	Logger          *slog.Logger
}

// NetBoxShadowSyncer synchronizes NetBox v4 REST and webhook objects into Marrow while respecting ownership cutovers.
type NetBoxShadowSyncer struct {
	client          *reconciler.Client
	netboxBase      *url.URL
	netboxToken     string
	httpClient      *http.Client
	principalID     string
	maxBatchSize    int
	checkName       string
	proposalCheckFn func(ctx context.Context, proposalID, snapshotID string) (reconciler.CheckReport, error)
	logger          *slog.Logger

	mu                sync.RWMutex
	cutoverFields     map[string]map[string]bool
	cutoverKinds      map[string]map[string]bool
	deadLetteredCount int64
}

// NewNetBoxShadowSyncer validates cfg and constructs a NetBoxShadowSyncer.
func NewNetBoxShadowSyncer(cfg SyncerConfig) (*NetBoxShadowSyncer, error) {
	if cfg.Marrow == nil {
		return nil, errors.New("syncer requires Marrow reconciler client")
	}
	var parsedBase *url.URL
	if rawURL := strings.TrimSpace(cfg.NetBoxURL); rawURL != "" {
		u, err := url.Parse(strings.TrimRight(rawURL, "/"))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("invalid NetBoxURL %q", cfg.NetBoxURL)
		}
		parsedBase = u
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	batchSize := cfg.MaxBatchSize
	if batchSize <= 0 {
		batchSize = defaultMaxBatchSize
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &NetBoxShadowSyncer{
		client:          cfg.Marrow,
		netboxBase:      parsedBase,
		netboxToken:     strings.TrimSpace(cfg.NetBoxToken),
		httpClient:      hc,
		principalID:     firstNonEmpty(strings.TrimSpace(cfg.PrincipalID), defaultPrincipalID),
		maxBatchSize:    batchSize,
		checkName:       firstNonEmpty(strings.TrimSpace(cfg.CheckName), defaultCheckName),
		proposalCheckFn: cfg.ProposalCheckFn,
		logger:          logger,
		cutoverFields:   make(map[string]map[string]bool),
		cutoverKinds:    make(map[string]map[string]bool),
	}, nil
}

// DeadLetteredCount returns the number of non-retryable FIELD_OWNER_VIOLATION rejections recorded.
func (s *NetBoxShadowSyncer) DeadLetteredCount() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.deadLetteredCount
}

// IsFieldCutOver reports whether an Intended field on (kindID, entityID) has been handed off away from NetBox.
func (s *NetBoxShadowSyncer) IsFieldCutOver(kindID, entityID, field string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isFieldCutOverLocked(kindID, entityID, field)
}

func (s *NetBoxShadowSyncer) isFieldCutOverLocked(kindID, entityID, field string) bool {
	if km := s.cutoverKinds[kindID]; km != nil && (km["*"] || km[field]) {
		return true
	}
	em := s.cutoverFields[entityID]
	return em != nil && (em["*"] || em[field])
}

// FilterEntities strips any Intended fields recorded in cutoverFields or cutoverKinds while preserving Observed mutations.
func (s *NetBoxShadowSyncer) FilterEntities(in []reconciler.IngestEntity) []reconciler.IngestEntity {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]reconciler.IngestEntity, 0, len(in))
	for _, ent := range in {
		if ent.Plane != "intended" {
			out = append(out, ent)
			continue
		}
		if ent.Op == "delete" {
			if len(s.cutoverKinds[ent.KindID]) == 0 && len(s.cutoverFields[ent.EntityID]) == 0 {
				out = append(out, ent)
			}
			continue
		}
		kept := make(map[string]any, len(ent.Fields))
		for k, v := range ent.Fields {
			if !s.isFieldCutOverLocked(ent.KindID, ent.EntityID, k) {
				kept[k] = v
			}
		}
		if len(kept) > 0 {
			cp := ent
			cp.Fields = kept
			out = append(out, cp)
		}
	}
	return out
}

// IngestBatch strips cut-over Intended fields, submits a per_plane_partial ingest to main, and dead-letters 207 rejections.
func (s *NetBoxShadowSyncer) IngestBatch(ctx context.Context, idempotencyKey string, entities []reconciler.IngestEntity) (reconciler.IngestReceipt, error) {
	filtered := s.FilterEntities(entities)
	if len(filtered) == 0 {
		return reconciler.IngestReceipt{HTTPStatus: http.StatusOK, BranchID: 0}, nil
	}
	key := firstNonEmpty(strings.TrimSpace(idempotencyKey), contentIdempotencyKey("netbox:batch:", 0, filtered))
	receipt, err := s.client.Ingest(ctx, reconciler.IngestRequest{
		BranchID:            0,
		BatchMode:           "per_plane_partial",
		IdempotencyKey:      key,
		UpdateManagedFields: true,
		Entities:            filtered,
	})
	if err != nil {
		var apiErr *reconciler.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "FIELD_OWNER_VIOLATION" && len(apiErr.Rejected) > 0 {
			s.recordRejectedFields(apiErr.Rejected)
		}
		return receipt, err
	}
	if receipt.Partial || len(receipt.Rejected) > 0 {
		s.recordRejectedFields(receipt.Rejected)
	}
	return receipt, nil
}

func (s *NetBoxShadowSyncer) recordRejectedFields(rejected []reconciler.RejectedField) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rej := range rejected {
		if (rej.Code == "FIELD_OWNER_VIOLATION" || rej.Code == "") && !rej.Retryable && rej.EntityID != "" {
			field := firstNonEmpty(strings.TrimSpace(rej.Field), "*")
			if s.cutoverFields[rej.EntityID] == nil {
				s.cutoverFields[rej.EntityID] = make(map[string]bool)
			}
			s.cutoverFields[rej.EntityID][field] = true
			s.deadLetteredCount++
			s.logger.Warn("dead-lettered cut-over netbox field", "entity_id", rej.EntityID, "kind_id", rej.KindID, "field", field, "owner", rej.Owner)
		}
	}
}

// SyncAll fetches all 7 NetBox DCIM and IPAM endpoints in dependency order and ingests idempotently into Marrow.
func (s *NetBoxShadowSyncer) SyncAll(ctx context.Context) (reconciler.IngestReceipt, error) {
	if s.netboxBase == nil {
		return reconciler.IngestReceipt{}, errors.New("SyncAll requires NetBoxURL")
	}
	var all []reconciler.IngestEntity
	for _, ep := range orderedNetBoxEndpoints {
		records, err := s.fetchPaginatedNetBox(ctx, ep[1])
		if err != nil {
			return reconciler.IngestReceipt{}, fmt.Errorf("fetch %s: %w", ep[1], err)
		}
		for _, raw := range records {
			mapped, mErr := MapNetBoxObject(ep[0], "update", raw)
			if mErr != nil {
				return reconciler.IngestReceipt{}, fmt.Errorf("map %s: %w", ep[0], mErr)
			}
			all = append(all, mapped...)
		}
	}
	filtered := s.FilterEntities(all)
	if len(filtered) == 0 {
		return reconciler.IngestReceipt{HTTPStatus: http.StatusOK, BranchID: 0}, nil
	}
	combined := reconciler.IngestReceipt{HTTPStatus: http.StatusOK}
	for chunkIdx, start := 0, 0; start < len(filtered); chunkIdx, start = chunkIdx+1, start+s.maxBatchSize {
		chunk := filtered[start:min(start+s.maxBatchSize, len(filtered))]
		rec, err := s.IngestBatch(ctx, contentIdempotencyKey("netbox:sync:", chunkIdx, chunk), chunk)
		if err != nil {
			return combined, err
		}
		combined.BranchID, combined.SnapshotSeq, combined.SnapshotID = rec.BranchID, rec.SnapshotSeq, rec.SnapshotID
		combined.ProvenanceID, combined.OutboxSeq, combined.Replayed = rec.ProvenanceID, rec.OutboxSeq, rec.Replayed
		combined.DriftIDs = append(combined.DriftIDs, rec.DriftIDs...)
		if rec.Partial || rec.HTTPStatus == http.StatusMultiStatus {
			combined.Partial, combined.HTTPStatus = true, http.StatusMultiStatus
			combined.Rejected = append(combined.Rejected, rec.Rejected...)
		}
	}
	return combined, nil
}

// HandleOutboxEvent updates the local ownership cutover ledger and runs optional proposal checks.
func (s *NetBoxShadowSyncer) HandleOutboxEvent(ctx context.Context, ev reconciler.OutboxEvent) error {
	switch ev.EventType {
	case "ownership.cutover":
		return s.handleOwnershipCutoverEvent(ctx, ev)
	case "proposal.opened", "proposal.submitted":
		propID := extractStr(ev.Payload, "proposal_id")
		if s.proposalCheckFn == nil || propID == "" {
			return nil
		}
		report, err := s.proposalCheckFn(ctx, propID, extractStr(ev.Payload, "snapshot_id"))
		if err != nil {
			return err
		}
		report.Name = firstNonEmpty(strings.TrimSpace(report.Name), s.checkName)
		_, err = s.client.ReportProposalCheck(ctx, propID, report)
		return err
	default:
		return nil
	}
}

func (s *NetBoxShadowSyncer) handleOwnershipCutoverEvent(ctx context.Context, ev reconciler.OutboxEvent) error {
	if plane := extractStr(ev.Payload, "plane"); plane != "" && plane != "intended" {
		return nil
	}
	kindID := extractStr(ev.Payload, "kind_id")
	fromP, toP := extractStr(ev.Payload, "from_principal"), extractStr(ev.Payload, "to_principal")
	if s.principalID != "" && fromP != "" && fromP != s.principalID && toP != s.principalID {
		return nil
	}
	entityIDs, fields := extractStringSlice(ev.Payload["entity_ids"]), extractStringSlice(ev.Payload["fields"])
	affectedCount, _ := extractInt64(ev.Payload, "affected_entities")

	if s.principalID != "" && toP == s.principalID {
		s.clearCutoverEntries(kindID, entityIDs, fields)
		return nil
	}
	if len(fields) > 0 {
		s.recordCutoverEntries(kindID, entityIDs, fields, int(affectedCount))
		return nil
	}
	if s.client != nil && kindID != "" {
		matched := 0
		err := s.client.ListEntities(ctx, 0, kindID, func(snap reconciler.EntitySnapshot) error {
			matched++
			s.syncEntityManagedFields(snap)
			return nil
		})
		if err == nil && matched > 0 {
			return nil
		}
	}
	s.recordCutoverEntries(kindID, entityIDs, []string{"*"}, int(affectedCount))
	return nil
}

func (s *NetBoxShadowSyncer) syncEntityManagedFields(snap reconciler.EntitySnapshot) {
	if snap.EntityID == "" || len(snap.ManagedFields) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for field, owner := range snap.ManagedFields {
		if owner == "" || owner == s.principalID {
			delete(s.cutoverFields[snap.EntityID], field)
			continue
		}
		if s.cutoverFields[snap.EntityID] == nil {
			s.cutoverFields[snap.EntityID] = make(map[string]bool)
		}
		s.cutoverFields[snap.EntityID][field] = true
	}
}

func (s *NetBoxShadowSyncer) recordCutoverEntries(kindID string, entityIDs, fields []string, affectedCount int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, eid := range entityIDs {
		if s.cutoverFields[eid] == nil {
			s.cutoverFields[eid] = make(map[string]bool)
		}
		for _, f := range fields {
			s.cutoverFields[eid][f] = true
		}
	}
	if kindID != "" && (len(entityIDs) == 0 || affectedCount > len(entityIDs)) {
		if s.cutoverKinds[kindID] == nil {
			s.cutoverKinds[kindID] = make(map[string]bool)
		}
		for _, f := range fields {
			s.cutoverKinds[kindID][f] = true
		}
	}
}

func (s *NetBoxShadowSyncer) clearCutoverEntries(kindID string, entityIDs, fields []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(entityIDs) == 0 && kindID != "" {
		if len(fields) == 0 {
			delete(s.cutoverKinds, kindID)
		} else {
			for _, f := range fields {
				delete(s.cutoverKinds[kindID], f)
			}
		}
	}
	for _, eid := range entityIDs {
		if len(fields) == 0 {
			delete(s.cutoverFields, eid)
		} else {
			for _, f := range fields {
				delete(s.cutoverFields[eid], f)
			}
		}
	}
}

func (s *NetBoxShadowSyncer) fetchPaginatedNetBox(ctx context.Context, path string) ([]map[string]any, error) {
	nextURL := s.netboxBase.ResolveReference(&url.URL{Path: path}).String()
	var out []map[string]any
	for page := 0; page < maxNetBoxPages && nextURL != ""; page++ {
		parsedNext, err := url.Parse(nextURL)
		if err != nil {
			return nil, fmt.Errorf("parse pagination URL %q: %w", nextURL, err)
		}
		resolved := s.netboxBase.ResolveReference(parsedNext)
		if !strings.EqualFold(resolved.Scheme, s.netboxBase.Scheme) || !strings.EqualFold(resolved.Host, s.netboxBase.Host) {
			return nil, fmt.Errorf("refusing cross-origin pagination redirect to %q", resolved.Host)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolved.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if s.netboxToken != "" {
			req.Header.Set("Authorization", "Token "+s.netboxToken)
		}
		resp, err := s.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxNetBoxPageBytes+1))
		resp.Body.Close()
		if readErr != nil || len(body) > maxNetBoxPageBytes || resp.StatusCode != http.StatusOK {
			if readErr != nil {
				return nil, readErr
			}
			return nil, fmt.Errorf("netbox HTTP %d (%d bytes) on %s", resp.StatusCode, len(body), resolved.Path)
		}
		var pagePayload struct {
			Next    *string          `json:"next"`
			Results []map[string]any `json:"results"`
		}
		if err := json.Unmarshal(body, &pagePayload); err != nil {
			return nil, fmt.Errorf("decode netbox page %s: %w", resolved.Path, err)
		}
		out = append(out, pagePayload.Results...)
		nextURL = ""
		if pagePayload.Next != nil {
			nextURL = strings.TrimSpace(*pagePayload.Next)
		}
	}
	return out, nil
}

func contentIdempotencyKey(prefix string, chunkIdx int, entities []reconciler.IngestEntity) string {
	raw, _ := json.Marshal(entities)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%s%d:%s", prefix, chunkIdx, hex.EncodeToString(sum[:16]))
}

func extractStringSlice(v any) []string {
	var out []string
	switch list := v.(type) {
	case []string:
		for _, s := range list {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
	case []any:
		for _, item := range list {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	return out
}
