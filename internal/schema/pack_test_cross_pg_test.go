package schema

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	testDCIMPackYAML = `api_version: marrow.pack/v1
id: net.dcim
version: 1.2.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
    constraints:
      - id: device_hostname_unique
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [hostname]
        null_semantics: nulls_not_distinct
`
	testBGPPackYAML = `api_version: marrow.pack/v1
id: net.bgp
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - { id: net.dcim, version_range: "^1.0.0" }
schema_kinds:
  - name: PeerAspect
    fields:
      device_id: { type: entity_ref, target_kind: "net.dcim.Device", plane: intended, required: true }
      local_asn: { type: int64, plane: intended, required: true }
      peer_ip: { type: string, plane: intended, required: true }
    constraints:
      - id: peer_aspect_one_per_device
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: []
        fields: [device_id]
        null_semantics: nulls_not_distinct
`
	testBGPFixtureYAML = `valid_entities:
  - kind: net.dcim.Device
    entity_id: "01950000-0000-7000-8000-000000000001"
    fields:
      hostname: "spine-01"
  - kind: net.dcim.Device
    entity_id: "01950000-0000-7000-8000-000000000002"
    fields:
      hostname: "spine-02"
  - kind: PeerAspect
    entity_id: "01950000-0000-7000-8000-000000000011"
    fields:
      device_id: "01950000-0000-7000-8000-000000000001"
      local_asn: 65001
      peer_ip: "192.0.2.1"
  - kind: PeerAspect
    entity_id: "01950000-0000-7000-8000-000000000012"
    fields:
      device_id: "01950000-0000-7000-8000-000000000002"
      local_asn: 65002
      peer_ip: "192.0.2.2"
invalid_entities:
  - kind: PeerAspect
    entity_id: "01950000-0000-7000-8000-000000000021"
    expected_error_code: CONSTRAINT_VIOLATION
    fields:
      device_id: "01950000-0000-7000-8000-000000000001"
      local_asn: 65099
      peer_ip: "192.0.2.99"
  - kind: PeerAspect
    entity_id: "01950000-0000-7000-8000-000000000022"
    expected_error_code: unique_tuple
    fields:
      device_id: "01950000-0000-7000-8000-000000000002"
      local_asn: 65098
      peer_ip: "192.0.2.98"
  - kind: PeerAspect
    entity_id: "01950000-0000-7000-8000-000000000023"
    expected_error_code: missing_entity_ref
    fields:
      device_id: "01950000-0000-7000-8000-000000009999"
      local_asn: 65003
      peer_ip: "192.0.2.3"
`
)

func TestRunPackTest_CrossPackMissingDependencyOffline(t *testing.T) {
	aloneDir := t.TempDir()
	bgpDir := filepath.Join(aloneDir, "net-bgp")
	writeFile(t, filepath.Join(bgpDir, "pack.yaml"), testBGPPackYAML)

	rep, err := RunPackTest(context.Background(), bgpDir, PackTestOptions{
		DSN: "postgres://marrow:marrow@127.0.0.1:1/marrow?sslmode=disable",
	})
	if err != nil {
		t.Fatalf("expected diagnostic report before DB connect, got error: %v", err)
	}
	if rep.Status != "fail" || !hasDiagCode(rep, "MISSING_PACK_DEPENDENCY") {
		t.Fatalf("expected MISSING_PACK_DEPENDENCY, got %+v", rep)
	}
}

func TestPG_RunPackTest_CrossPackWorkspaceAndSiblingDiscovery(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	wsDir := t.TempDir()
	dcimDir := filepath.Join(wsDir, "packs", "net-dcim")
	bgpInWsDir := filepath.Join(wsDir, "packs", "net-bgp")
	writeFile(t, filepath.Join(dcimDir, "pack.yaml"), testDCIMPackYAML)
	writeFile(t, filepath.Join(bgpInWsDir, "pack.yaml"), testBGPPackYAML)
	writeFile(t, filepath.Join(bgpInWsDir, "fixtures", "peer_aspect.yaml"), testBGPFixtureYAML)

	t.Run("explicit_workspace_flag", func(t *testing.T) {
		rep, err := RunPackTest(ctx, bgpInWsDir, PackTestOptions{DSN: dsn, WorkspaceDir: wsDir})
		if err != nil {
			t.Fatalf("RunPackTest(--workspace) error: %v", err)
		}
		if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("expected pass with --workspace, got %+v", rep)
		}
	})

	t.Run("explicit_workspace_with_external_target", func(t *testing.T) {
		onlyDepWs := t.TempDir()
		writeFile(t, filepath.Join(onlyDepWs, "packs", "net-dcim", "pack.yaml"), testDCIMPackYAML)

		externalTarget := filepath.Join(t.TempDir(), "net-bgp")
		writeFile(t, filepath.Join(externalTarget, "pack.yaml"), testBGPPackYAML)
		writeFile(t, filepath.Join(externalTarget, "fixtures", "peer_aspect.yaml"), testBGPFixtureYAML)

		rep, err := RunPackTest(ctx, externalTarget, PackTestOptions{DSN: dsn, WorkspaceDir: onlyDepWs})
		if err != nil {
			t.Fatalf("RunPackTest(external target + --workspace) error: %v", err)
		}
		if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("expected pass for external target with --workspace, got %+v", rep)
		}
	})

	t.Run("zero_config_sibling_pack_discovery", func(t *testing.T) {
		rep, err := RunPackTest(ctx, bgpInWsDir, PackTestOptions{DSN: dsn})
		if err != nil {
			t.Fatalf("RunPackTest(sibling discovery) error: %v", err)
		}
		if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("expected pass via sibling pack discovery, got %+v", rep)
		}
	})
}

func TestPG_RunPackTest_RelationFixturesDAGAcyclic(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	topoPackYAML := `api_version: marrow.pack/v1
id: net.topology
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Node
    fields:
      name: { type: string, plane: intended, required: true }
relation_kinds:
  - name: uplink
    from_kinds: [Node]
    to_kinds: [Node]
    cardinality: many_to_many
    cascade_delete: restrict
    plane: intended
    constraints:
      - id: uplink_dag_acyclic
        primitive: dag_acyclic
        enforcement: write_time_invariant
        scope: []
        mode: indexed_walk
        max_traversal_nodes: 1000
        max_witness_hops: 32
  - name: peer_link
    from_kinds: [Node]
    to_kinds: [Node]
    cardinality: many_to_many
    cascade_delete: restrict
    plane: intended
`
	validDAGFixtures := `valid_entities:
  - kind: Node
    entity_id: "01950000-0000-7000-8000-000000000101"
    fields: { name: "node-a" }
  - kind: Node
    entity_id: "01950000-0000-7000-8000-000000000102"
    fields: { name: "node-b" }
  - kind: Node
    entity_id: "01950000-0000-7000-8000-000000000103"
    fields: { name: "node-c" }
valid_relations:
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000101"
    dst_id: "01950000-0000-7000-8000-000000000102"
  - relation_kind: net.topology.uplink
    src_id: "01950000-0000-7000-8000-000000000102"
    dst_id: "01950000-0000-7000-8000-000000000103"
  - relation_kind: peer_link
    src_id: "01950000-0000-7000-8000-000000000101"
    dst_id: "01950000-0000-7000-8000-000000000103"
invalid_relations:
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000103"
    dst_id: "01950000-0000-7000-8000-000000000101"
    expected_error_code: CONSTRAINT_VIOLATION
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000103"
    dst_id: "01950000-0000-7000-8000-000000000101"
    expected_error_code: dag_acyclic
  - relation_kind: peer_link
    src_id: "01950000-0000-7000-8000-000000000101"
    dst_id: "01950000-0000-7000-8000-000000009999"
    expected_error_code: missing_entity_ref
`
	packDir := writeTempPack(t, topoPackYAML, validDAGFixtures)
	rep, err := RunPackTest(ctx, packDir, PackTestOptions{DSN: dsn})
	if err != nil {
		t.Fatalf("RunPackTest(DAG relation fixtures) error: %v", err)
	}
	if rep.Status != "pass" || len(rep.Diagnostics) != 0 {
		t.Fatalf("expected DAG relation fixtures to pass, got %+v", rep)
	}

	failingDAGFixtures := `valid_entities:
  - kind: Node
    entity_id: "01950000-0000-7000-8000-000000000201"
    fields: { name: "node-a" }
  - kind: Node
    entity_id: "01950000-0000-7000-8000-000000000202"
    fields: { name: "node-b" }
  - kind: Node
    entity_id: "01950000-0000-7000-8000-000000000203"
    fields: { name: "node-c" }
valid_relations:
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000201"
    dst_id: "01950000-0000-7000-8000-000000000202"
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000202"
    dst_id: "01950000-0000-7000-8000-000000000203"
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000203"
    dst_id: "01950000-0000-7000-8000-000000000201"
invalid_relations:
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000201"
    dst_id: "01950000-0000-7000-8000-000000000203"
    expected_error_code: dag_acyclic
  - relation_kind: uplink
    src_id: "01950000-0000-7000-8000-000000000203"
    dst_id: "01950000-0000-7000-8000-000000000201"
    expected_error_code: RANGE_VIOLATION
`
	badDir := writeTempPack(t, topoPackYAML, failingDAGFixtures)
	badRep, err := RunPackTest(ctx, badDir, PackTestOptions{DSN: dsn})
	if err != nil {
		t.Fatalf("RunPackTest(failing DAG relation fixtures) error: %v", err)
	}
	if badRep.Status != "fail" ||
		!hasDiagCode(badRep, "FIXTURE_VALID_RELATION_FAILED") ||
		!hasDiagCode(badRep, "FIXTURE_INVALID_RELATION_ACCEPTED") ||
		!hasDiagCode(badRep, "FIXTURE_ERROR_CODE_MISMATCH") {
		t.Fatalf("expected all 3 relation fixture diagnostics, got %+v", badRep)
	}
}
