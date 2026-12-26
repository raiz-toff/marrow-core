export type ColorScheme = "light" | "dark";
export type ThemeDensity = "default" | "compact";

export type CanonicalColorToken =
  | "--marrow-bg-canvas"
  | "--marrow-bg-surface"
  | "--marrow-fg-primary"
  | "--marrow-fg-muted"
  | "--marrow-border-default"
  | "--marrow-accent"
  | "--marrow-status-ok"
  | "--marrow-status-drift"
  | "--marrow-status-error";

export type CanonicalFontToken = "--marrow-font-sans" | "--marrow-font-mono";

export type CanonicalRadiusToken = "--marrow-radius-sm" | "--marrow-radius-md";

export type CanonicalTokenName =
  | CanonicalColorToken
  | CanonicalFontToken
  | CanonicalRadiusToken;

export interface ThemeOverrideInput {
  color_scheme?: string;
  density?: string;
  tokens?: Readonly<Record<string, string>>;
}

export interface BootstrapTheme {
  color_scheme?: string;
  density?: string;
  tokens?: Record<string, string>;
  locked?: boolean;
}

export interface DefaultSortHint {
  field: string;
  dir: "asc" | "desc";
}

export interface FieldSectionHint {
  label: string;
  fields: string[];
}

export interface UIHintsDescriptor {
  display_field?: string;
  list_columns?: string[];
  field_sections?: FieldSectionHint[];
  status_mapping?: Record<string, "ok" | "warn" | "error" | "muted">;
  unit_suffix?: Record<string, string>;
  default_sort?: DefaultSortHint;
}

export interface FieldDescriptor {
  name: string;
  type: string;
  plane: "intended" | "observed" | "paired";
  field_owner?: string;
  owners?: string[];
  required?: boolean;
  values?: string[];
  target_kind?: string;
  bounds?: [number, number];
  family?: string;
  max_len?: number;
  schemes?: string[];
  min?: number;
  max?: number;
  untrusted_observed?: boolean;
  observed_constraint?: boolean;
}

export interface ConstraintDescriptor {
  id: string;
  primitive: string;
  scope?: string[];
  fields: string[];
  binding_id?: number;
  parent_kind?: string;
  parent_field?: string;
}

export interface SidecarAspectDescriptor {
  kind_id: string;
  pack_id: string;
  name: string;
  join_field: string;
  constraint_id: string;
}

export interface KindDescriptor {
  kind_id: string;
  pack_id: string;
  name: string;
  storage_epoch?: number;
  fields: FieldDescriptor[];
  constraints?: ConstraintDescriptor[];
  ui_hints?: UIHintsDescriptor;
  sidecar_aspects?: SidecarAspectDescriptor[];
}

export interface RelationDescriptor {
  name: string;
  pack_id: string;
  from_kind: string;
  to_kind: string;
  cardinality?: string;
  dag_acyclic?: boolean;
}

export interface PrincipalSummary {
  principal_id: string;
  principal_type: string;
  can_revert_force: boolean;
}

export interface KindViewOverride {
  list_columns?: string[];
  field_sections?: string[] | FieldSectionHint[];
  default_sort?: DefaultSortHint;
  default_plugin?: string;
  locked?: boolean;
}

export interface ViewsOverride {
  kinds?: Record<string, KindViewOverride>;
}

export interface PluginSlotLayout {
  min_height_px?: number;
  max_height_px?: number;
  resizable?: boolean;
}

export interface PluginCapabilities {
  operations?: string[];
  schema_kinds?: string[];
  planes?: string[];
  clipboard_write?: boolean;
}

export interface PluginSlot {
  slot_id: string;
  target_kinds?: string[];
  label?: string;
  layout?: PluginSlotLayout;
}

export interface BootstrapPlugin {
  id: string;
  version: string;
  sdk_protocol_range: string;
  tier: string;
  profile: string;
  source: string;
  base_url: string;
  entry_url: string;
  index: string;
  bundle_digest: string;
  slots: PluginSlot[];
  clipboard_write: boolean;
  connect_allowlist: string[];
  requested_capabilities?: PluginCapabilities;
  granted_capabilities?: string[];
  asset_digests?: Record<string, string>;
}

export interface BootstrapPack {
  id: string;
  version: string;
  source: string;
}

export interface DisabledOverlayEntry {
  kind: string;
  id: string;
  version?: string;
  source: string;
  reason: string;
}

export interface BlueprintParamDescriptor {
  name: string;
  type: string;
  target_kind?: string;
  schemes?: string[];
  values?: string[];
}

export interface BlueprintEmitSummary {
  kind_id: string;
  count: number;
}

export interface BlueprintDescriptor {
  id: string;
  pack_id: string;
  pack_version: string;
  template_origin_ref: string;
  root_kind: string;
  params: BlueprintParamDescriptor[];
  emitted_kinds: BlueprintEmitSummary[];
  total_entities: number;
}

export interface ExpandBlueprintInput {
  blueprint_id: string;
  namespace_id?: string;
  params: Record<string, unknown>;
}

export interface ExpandBlueprintResponse {
  branch_id: number;
  blueprint_id: string;
  template_origin_ref: string;
  root_kind: string;
  root_entity_id: string;
  emitted_count: number;
  aliases: Record<string, string>;
  snapshot_id: string;
  snapshot_seq: number;
  provenance_id: string;
}

export interface ThemePackDescriptor {
  id: string;
  version: string;
  name: string;
  color_scheme: ColorScheme;
  density: ThemeDensity;
  tokens: Record<string, string>;
  source: string;
}

export interface LockedViewsDescriptor {
  theme: boolean;
  kinds: Record<string, boolean>;
}

export interface UserPreferencesPayload {
  theme_id?: string;
  color_scheme?: ColorScheme;
  density?: ThemeDensity;
  default_namespace_id?: string;
  view_overrides?: Record<string, Record<string, unknown>>;
  slot_winners?: Record<string, string>;
}

export interface UIBootstrapPayload {
  layers: string[];
  theme: BootstrapTheme;
  views: ViewsOverride;
  plugins: BootstrapPlugin[];
  packs: BootstrapPack[];
  disabled: DisabledOverlayEntry[];
  principal?: PrincipalSummary;
  kinds?: KindDescriptor[];
  relations?: RelationDescriptor[];
  blueprints?: BlueprintDescriptor[];
  themes?: ThemePackDescriptor[];
  locked_views?: LockedViewsDescriptor;
}

export interface BranchRecord {
  branch_id: number;
  name: string;
  parent_branch_id: number | null;
  base_snapshot_seq: number;
  head_snapshot_seq: number;
  last_snapshot_seq: number;
  last_intended_seq: number;
  last_observed_seq: number;
  pinned_schema_bundle_id: string;
  status: string;
  pin_state: string;
  hot_pin_expires_at: string | null;
  snapshot_id: string;
}

export interface SchemaKindRecord {
  kind_id: string;
  pack_id: string;
  kind_name: string;
  schema_bundle_id: string;
  storage_epoch: number;
  spec_table: string;
  obs_table: string;
  spec_columns: string[];
  obs_columns: string[];
}

export interface EntityRecord {
  branch_id: number;
  snapshot_id: string;
  namespace_id?: string;
  kind_id: string;
  entity_id: string;
  template_origin_ref?: string;
  intended: Record<string, unknown> | null;
  observed: Record<string, unknown> | null;
  untrusted_observed: boolean;
  untrusted_redacted: boolean;
  managed_fields?: Record<string, string>;
}

export interface EntityListPage {
  snapshot_id: string;
  snapshot_seq: number | null;
  items: EntityRecord[];
  next_cursor: string | null;
  truncated: boolean;
  scanned_rows: number;
}

export interface ListEntitiesParams {
  kind: string;
  limit?: number;
  maxScanRows?: number;
  snapshotSeq?: number;
  namespaceId?: string;
  cursor?: string;
  includeIntended?: boolean;
  includeObserved?: boolean;
  equals?: Readonly<Record<string, string | number | boolean>>;
}

export interface DriftRecord {
  drift_id: string;
  branch_id: number;
  entity_id: string;
  kind_id: string;
  field_name: string;
  intended_value: unknown;
  observed_value: unknown;
  intended_snapshot_id: string;
  observed_snapshot_id: string;
  status: string;
  severity: string;
  detected_snap_seq: number;
  untrusted_observed: boolean;
  untrusted_redacted: boolean;
}

export interface DriftListPage {
  branch_id: number;
  items: DriftRecord[];
  truncated: boolean;
}

export interface EntityMutationInput {
  op: "create" | "update" | "delete";
  kind_id: string;
  entity_id: string;
  namespace_id?: string;
  plane?: "intended" | "observed";
  fields?: Record<string, unknown>;
}

export interface CommitMutationResponse {
  branch_id: number;
  snapshot_seq: number;
  snapshot_id: string;
  provenance_id?: string;
}

export interface AdoptDriftInput {
  drift_ids: string[];
  source_branch_id?: number;
  target_branch_id?: number;
  branch_name?: string;
}

export interface AdoptDriftResponse {
  branch_id: number;
  created_branch?: boolean;
  snapshot_id: string;
  adopted_count: number;
}

export interface DiffMutationItem {
  kind_id: string;
  entity_id: string;
  namespace_id?: string;
  template_origin_ref?: string;
  op: string;
  plane?: string;
  before?: Record<string, unknown> | null;
  after?: Record<string, unknown> | null;
  changed_fields?: string[];
}

export interface MergeConflictItem {
  kind: string;
  kind_id?: string;
  entity_id?: string;
  field?: string;
  base_value?: unknown;
  source_value?: unknown;
  target_value?: unknown;
  message?: string;
  fix_hint?: string;
}

export interface BranchDiffReport {
  source_branch_id: number;
  target_branch_id: number;
  base_snapshot_seq: number;
  source_snapshot_id: string;
  target_snapshot_id: string;
  mutations: DiffMutationItem[];
  relations_added?: number;
  relations_removed?: number;
  trace_a_deltas?: string[];
}

export interface ValidateMergeReport {
  mergeable: boolean;
  status: string;
  conflicts: MergeConflictItem[];
  trace_a_deltas?: string[];
  truncated_witnesses?: boolean;
}

export interface ExternalCheckRecord {
  check_id: string;
  proposal_id: string;
  snapshot_id: string;
  producer_principal: string;
  name: string;
  status: "pass" | "fail" | "pending" | "stale";
  required_for_merge: boolean;
  summary: string;
  artifact_uri?: string;
  signed_digest?: string;
  reported_at: string;
  stale?: boolean;
}

export interface ProposalRecord {
  proposal_id: string;
  branch_id: number;
  target_branch_id: number;
  snapshot_id: string;
  author_principal: string;
  status: string;
  rationale?: string;
  created_at?: string;
  updated_at?: string;
  external_checks?: ExternalCheckRecord[];
}

export interface ProvenanceRecord {
  provenance_id: string;
  branch_id: number;
  snapshot_seq: number;
  snapshot_id: string;
  principal_id: string;
  principal_type: string;
  operation: string;
  rationale_ref?: string;
  committed_at: string;
}

export interface RevertResponse {
  staging_branch_id: number;
  snapshot_id: string;
  provenance_id: string;
}

export interface NeighborhoodRelation {
  from_kind: string;
  from_id: string;
  rel_type: string;
  to_kind: string;
  to_id: string;
  plane: string;
}

export interface NeighborhoodPage {
  branch_id: number;
  root_kind: string;
  root_id: string;
  entities: EntityRecord[];
  relations: NeighborhoodRelation[];
  truncated: boolean;
  frontier_truncated_ids: string[];
}

export interface PoolAllocateInput {
  branch_id: number;
  binding_id: number;
  scope_key?: string;
  prefix_len?: number;
  range_size?: number;
  namespace_id?: string;
  supernet_cidr?: string;
  range_kind?: string;
  pool_min?: number;
  pool_max?: number;
  span_size?: number;
}

export interface PoolLeaseRecord {
  lease_id: string;
  branch_id: number;
  binding_id: number;
  allocated_value: string;
  expires_at: string;
  value?: string;
  leased_cidr?: string;
  leased_range?: string;
}

export const MARROW_LOCAL_OWNER = "@marrow";

export interface OwnershipCutoverInput {
  namespace_id?: string;
  kind_id: string;
  entity_ids?: string[];
  equals_filters?: Record<string, string | number | boolean>;
  fields?: string[];
  plane?: "intended" | "observed";
  from_principal: string;
  to_principal?: string;
  mode?: "transfer" | "release";
  idempotency_key?: string;
  rationale?: string;
}

export interface OwnershipCutoverResponse {
  mode: "transfer" | "release";
  kind_id: string;
  from_principal: string;
  to_principal: string;
  affected_entities: number;
  affected_fields: number;
  snapshot_seq: number;
  snapshot_id: string;
  provenance_id: string;
  outbox_seq?: number | null;
  replayed: boolean;
}

export interface RejectedFieldOwnership {
  entity_id?: string;
  kind_id?: string;
  plane?: string;
  field?: string;
  code?: string;
  owner?: string;
  principal_id?: string;
  message?: string;
  fix_hint?: string;
  retryable?: boolean;
}

export interface ApiErrorPayload {
  code: string;
  constraint_kind?: string;
  entity_id?: string;
  field?: string;
  principal_id?: string;
  from_bundle?: string;
  to_bundle?: string;
  error_count?: number;
  message?: string;
  witness?: Record<string, unknown>;
  fix_hint?: string;
  retryable?: boolean;
  rejected?: ReadonlyArray<RejectedFieldOwnership>;
}

export interface AuthMethodsResponse {
  mode: "local" | "external";
  policy_profile: "standard" | "enterprise";
  adapters: string[];
  session_ttl_seconds: number;
  idle_timeout_seconds: number;
}

export type AuthLoginInput =
  | { adapter: "cli-login"; ticket: string }
  | { adapter: "userpass"; username: string; password: string };

export interface AuthSessionResponse {
  principal_id: string;
  actor_id?: string;
  principal_type: string;
  expires_at: string;
  token: string;
}

export interface PasskeyBeginResponse {
  challenge_id: string;
  challenge: string;
  rp_id: string;
  allow_credentials?: string[];
  timeout_ms: number;
}

export interface PasskeyFinishInput {
  challenge_id: string;
  credential_id: string;
  authenticator_data: string;
  client_data_json: string;
  signature: string;
}

export interface AuthLogoutResponse {
  status: string;
}

export interface AuthRevokeInput {
  principal_id: string;
  reason?: string;
}

export interface AuthRevokeResponse {
  status: string;
  principal_id: string;
  min_issued_at: string;
}

export interface EffectiveAclNamespacePolicy {
  require_4eyes: boolean;
  enforce_on_admins: boolean;
}

export interface EffectiveAclApprovalPolicies {
  require_4eyes: boolean;
  enforce_on_admins: boolean;
  namespaces: Record<string, EffectiveAclNamespacePolicy>;
}

export interface EffectiveAclResponse {
  principal_id: string;
  actor_id?: string;
  principal_type: string;
  policy_profile: "standard" | "enterprise";
  roles: string[];
  allowed_namespaces: string[];
  allowed_branches: string[];
  allowed_planes: string[];
  allowed_operations: string[];
  approval_policies: EffectiveAclApprovalPolicies;
  can_revoke: boolean;
  expires_at: string;
}

export const DEFAULT_NAMESPACE_ID = "00000000-0000-0000-0000-000000000000";

export type BulkDataFormat = "yaml" | "ndjson" | "csv";

export interface NamespaceRecord {
  namespace_id: string;
  name: string;
  description?: string;
  enforce_4eyes_on_admins: boolean;
  archived_at?: string;
  created_at: string;
}

export interface CreateNamespaceInput {
  name: string;
  description?: string;
  enforce_4eyes_on_admins?: boolean;
}

export interface UpdateNamespaceInput {
  description?: string;
  enforce_4eyes_on_admins?: boolean;
  archived?: boolean;
}

export interface BulkImportInput {
  format: BulkDataFormat;
  kind?: string;
  namespace_id?: string;
  create_branch_name?: string;
  payload: string;
}

export interface BulkImportRowError {
  index: number;
  code: string;
  message: string;
}

export interface BulkImportResponse {
  branch_id: number;
  branch_name: string;
  snapshot_id: string;
  staged_count: number;
  skipped_count: number;
  errors: BulkImportRowError[];
}

export interface BulkExportParams {
  kind: string;
  format: BulkDataFormat;
  namespaceId?: string;
}

export interface BulkExportResponse {
  body: string;
  content_type: string;
  filename: string;
}

export interface SchemaUpgradeViolationRecord {
  violation_id: string;
  entity_id: string;
  field_or_relation: string;
  error_code: string;
  message?: string;
}

export interface SchemaUpgradeRecord {
  upgrade_id: string;
  from_bundle_id: string;
  to_bundle_id: string;
  status: string;
  pending_violations_count: number;
  violations?: SchemaUpgradeViolationRecord[];
}
