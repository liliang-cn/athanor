/**
 * The shapes the Go side actually returns. Mirrored by hand from the structs
 * rather than generated, because there are few of them and a generator is a
 * second build step; when one of these drifts the compiler cannot catch it, so
 * a change to a Go response type has to change this file in the same commit.
 */

/** The knowledge contract's closed set. Every screen that colours something
 *  colours it by one of these, and nothing else in the product is saturated. */
export const GRADES = ["verified", "self_consistent", "asserted", "held", "refused", "untagged"] as const;
export type Grade = (typeof GRADES)[number];

/** What each rung means, in a sentence short enough to sit beside a number.
 *  Here rather than in a component so the shelf, the graph legend and the
 *  plan cannot teach three different meanings. */
export const GRADE_MEANING: Record<Grade, string> = {
  verified: "a named person kept it",
  self_consistent: "derived from something that stated it",
  asserted: "a model or a person said so; nobody checked",
  held: "waiting on a person",
  refused: "the vocabulary declined it",
  untagged: "no contract at all",
};

export const GRADE_CLASS: Record<Grade, string> = {
  verified: "text-verified",
  self_consistent: "text-self-consistent",
  asserted: "text-asserted",
  held: "text-held",
  refused: "text-refused",
  untagged: "text-untagged",
};

export interface Session {
  signed_in: boolean;
  actor?: string;
  clearance?: string;
  can_write: boolean;
  describe?: string;
  /** No key policy at all: show no sign-in form rather than one that would
   *  accept anything. */
  open: boolean;
}

export interface TallySlice {
  nodes: number;
  edges: number;
}
export interface ContractTally {
  verified: TallySlice;
  self_consistent: TallySlice;
  asserted: TallySlice;
  held: TallySlice;
  refused: TallySlice;
  untagged: TallySlice;
  /** Not a grade, and deliberately not in GRADES. These are the store's own
   *  records — decisions, chunks, documents and the edges holding them in
   *  place — which are how the brain remembers rather than what it knows.
   *  They used to be spread across `untagged` (the chunks, which carry no
   *  contract) and `verified` (the decisions, which carry a signed one), and
   *  both readings were wrong in opposite directions. */
  bookkeeping: TallySlice;
  unknown?: Record<string, TallySlice>;
}

export interface GradedRecord {
  id: string;
  edge: boolean;
  type?: string;
  content?: string;
  from?: string;
  to?: string;
  grade: Grade;
  state?: string;
  why?: string;
  source?: string;
  producer?: string;
  at?: string;
}

export interface Shelf {
  tally?: ContractTally;
  tally_error?: string;
  attention?: GradedRecord[];
  attention_error?: string;
}

export interface DecisionRecord {
  id: string;
  kind: string;
  actor: string;
  verdict: string;
  subject?: string;
  note?: string;
  at: string;
}

/** A live-database plan: what is read, what is masked, what never leaves. */
export interface Treatment {
  table: string;
  column: string;
  type?: string;
  pii_kind: string;
  sensitivity: number;
  action: string;
  reason?: string;
  by?: string;
  /** Shown MASKED for a column the classifier calls personal: the sample
   *  exists so a person can check the guess, not so the value reaches a
   *  screen before anybody agreed it may leave the database. */
  sample?: string;
  enters?: string;
  scan?: boolean;
}

export interface PlanCounts {
  columns: number;
  personal: number;
  dropped: number;
  masked: number;
  generalized: number;
  hashed: number;
  redacted: number;
  passed: number;
  reversible: number;
  /** Kept prose with nothing looking inside it — this plan's quietest leak. */
  unscanned_text: number;
}

export interface PlanSource {
  driver: string;
  /** The connection string with the password gone. The credential itself is
   *  never in a response and never in this type. */
  redacted?: string;
  schema?: string;
  tables?: string[];
}

export type PlanState = "draft" | "signed" | "superseded";

export interface Plan {
  id: string;
  source_key: string;
  source: PlanSource;
  columns: Treatment[];
  /** What a signature names. Signing quotes it back, so a plan amended in
   *  another tab is refused rather than silently signed. */
  hash: string;
  state: PlanState;
  counts: PlanCounts;
  created_by?: string;
  created_at: string;
  signed_by?: string;
  signed_at?: string;
  supersedes?: string;
  note?: string;
}

export interface RunReport {
  id: string;
  plan: string;
  source_key: string;
  started_at: string;
  ended_at: string;
  dry_run?: boolean;
  rows_read: number;
  chunks: number;
  triples: number;
  skipped: number;
  /** Columns the database has that the signed plan does not name. They were
   *  dropped; a non-empty list means a re-signing is owed. */
  drift?: string[];
  gone?: string[];
  errors?: string[];
}

/**
 * A follow keeping the brain in step with a live database.
 *
 * Mirrored field for field from `livedbFollowView` in
 * pkg/server/livedb_follows.go. The first version of this interface was
 * written from memory and had a `running: boolean` the server has never sent,
 * which is exactly the failure hand-mirroring is supposed to make loud: a
 * change to that struct has to change this one in the same commit.
 */
export interface Follow {
  id: string;
  plan: string;
  source_key?: string;
  /** The connection string with the password gone. The credential itself is
   *  never in a response and never in this type. */
  redacted?: string;
  namespace?: string;
  state: "running" | "stopped";
  started_at: string;
  stopped_at?: string;
  /** Why it stopped, already scrubbed of the credential the start carried. A
   *  follow that stopped for a reason stays listed until somebody clears it,
   *  so an operator learns why rather than finding it simply gone. */
  error?: string;
  /** The initial import's report, which exists only once the whole follow has
   *  ended: Run reports the pass it began with when it returns, and it
   *  returns when the following is over. */
  first_pass?: RunReport;
}

/* -------------------------------------------------------------- the review */

/** REVIEW_KIND_* without the prefix, which is what the screen shows. */
export type FindingKind = "conflict" | "duplicate" | "violation" | "guess" | "low_confidence" | "unknown";

/** REVIEW_VERB_* — the three answers a queue item takes. */
export type ReviewVerb = "accept" | "edit" | "reject";

/** One record a finding is about. The queue names its targets rather than
 *  rendering them, so a screen can show the ends of an edge without parsing
 *  a subject string back apart. */
export interface FindingTarget {
  kind?: string;
  id?: string;
  from?: string;
  to?: string;
  type?: string;
  key?: string;
}

/** One question in a job's queue. */
export interface Finding {
  id: string;
  kind: FindingKind;
  /** The record an answer acts on — not always the side a reader clicked. */
  subject: string;
  summary: string;
  /** The class of mistake, and what an `always` rule would match on. */
  shape?: string;
  rank?: number;
  targets?: FindingTarget[];
  provenance?: {
    source?: string;
    chunk?: number;
    producer?: string;
    model?: string;
    ontology?: string;
  };
  /** What somebody already said about this item, from the server rather than
   *  from this browser's memory of its own clicks. Absent is unanswered. */
  answer?: {
    verb: "REVIEW_VERB_ACCEPT" | "REVIEW_VERB_EDIT" | "REVIEW_VERB_REJECT" | "REVIEW_VERB_ALWAYS";
    by: string;
    note?: string;
    at?: string;
  };
}

export type JobState =
  | "JOB_STATE_PENDING"
  | "JOB_STATE_RUNNING"
  | "JOB_STATE_NEEDS_REVIEW"
  | "JOB_STATE_SUCCEEDED"
  | "JOB_STATE_FAILED";

export interface Job {
  id: string;
  state: JobState;
  stage?: string;
  error?: string;
  created_at?: string;
  expires_at?: string;
}

export interface FindingsAnswer {
  job_id: string;
  state: JobState;
  items: Finding[];
}

/** What a decision sends. `edit` is the only one that carries changes, and
 *  `into` is the only change that says two records are one record. */
export interface Decision {
  item_id: string;
  verb: "REVIEW_VERB_ACCEPT" | "REVIEW_VERB_EDIT" | "REVIEW_VERB_REJECT";
  by: string;
  note?: string;
  edit?: { type?: string; name?: string; from?: string; to?: string; into?: string };
}

export interface DecideAnswer {
  job_id: string;
  state: JobState;
  applied: number;
  remaining_holding: number;
  rejected?: { item_id: string; reason: string }[];
}

/** One load the brain holds, from GET /athanor/loads. */
export interface LoadRecord {
  id: string;
  digest: string;
  started: string;
  finished?: string;
}

/**
 * The vocabulary, and its versions.
 *
 * Mirrors pkg/ontologies.Version and alchemy.Proposal. The nav used to point
 * at CortexDB's own ontology page for this, which reads CortexDB's ontology
 * tables — a different store that Athanor never writes — so the screen said
 * "no ontology is saved in this store" about a brain with five published
 * versions in it.
 */
export type OntologyState = "draft" | "proposed" | "approved" | "published" | "retired";

export type ProposalKind = "entity" | "relation" | "relation_ends" | "attribute";

export interface Proposal {
  kind: ProposalKind;
  /** The undeclared type, in the spelling the records used. */
  type: string;
  /** How many records used it: a vocabulary gap or a typo. */
  records: number;
  from?: string[];
  to?: string[];
  /** What the ontology already says, for a widening — so the reader sees a diff. */
  declared_from?: string[];
  declared_to?: string[];
  sources?: string[];
  producers?: string[];
  example?: { id?: string; source?: string; chunk?: number };
}

export interface OntologyVersion {
  id: string;
  lineage: string;
  state: OntologyState;
  parent?: string;
  document: unknown;
  part?: string;
  proposals?: Proposal[];
  proposed_from?: string;
  created_by?: string;
  created_at: string;
  approved_by?: string;
  approved_at?: string;
  published_at?: string;
  retired_at?: string;
  note?: string;
}

export interface OntologyList {
  versions: OntologyVersion[] | null;
}

/* ------------------------------------------------------------------- rules */

export type RuleState = "draft" | "published" | "retired";

export interface Rule {
  id: string;
  lineage: string;
  state: RuleState;
  parent?: string;
  text: string;
  name?: string;
  confidence?: number;
  weight?: number;
  metadata?: Record<string, string>;
  note?: string;
  created_by?: string;
  created_at: string;
  published_by?: string;
  published_at?: string;
  retired_at?: string;
}

export interface RuleList {
  rules: Rule[] | null;
}

export interface RuleDerived {
  edge_id: string;
  from: string;
  to: string;
  type: string;
  confidence?: number;
  supports?: string[];
}

export interface RuleFiring {
  act?: string;
  rule: string;
  lineage: string;
  by: string;
  actor: string;
  at: string;
  note?: string;
  dry_run?: boolean;
  document?: string;
  iterations: number;
  candidates: number;
  created?: string[];
  unchanged?: string[];
  deleted?: string[];
  edges?: RuleDerived[];
  unresolved?: string[];
  ledger_error?: string;
}

export interface RuleFiringList {
  firings: RuleFiring[] | null;
}

export interface RuleDraftRequest {
  id: string;
  text: string;
  name?: string;
  note?: string;
  confidence?: number;
  weight?: number;
}

export interface RuleSignatureRequest {
  by?: string;
  note?: string;
}

export interface RulePublishResponse {
  rule: Rule;
  retired?: string;
  by: string;
}

export interface RuleRetireResponse {
  rule: Rule;
  by: string;
}

export interface RuleApplyRequest {
  by: string;
  note?: string;
  document?: string;
  dry_run?: boolean;
  delete_existing?: boolean;
  max_iterations?: number;
  max_derived?: number;
}

/* --------------------------------------------------------------- snapshots */

export type SnapshotState = "kept" | "dropped";

export interface SnapshotCounts {
  nodes: number;
  edges: number;
  orphans: number;
}

export interface SnapshotFooting {
  ontologies?: Record<string, string>;
  loads?: string[];
  more_loads?: boolean;
  load_count?: number;
}

export interface Snapshot {
  name: string;
  at: string;
  state: SnapshotState;
  actor: string;
  by?: string;
  note?: string;
  counts: SnapshotCounts;
  grades: ContractTally;
  footing: SnapshotFooting;
  replaced?: string;
  dropped_actor?: string;
  dropped_by?: string;
  dropped_at?: string;
  drop_note?: string;
}

export interface SnapshotList {
  snapshots: Snapshot[] | null;
  count: number;
}

export interface SnapshotTakeRequest {
  name: string;
  by: string;
  note?: string;
  replace?: boolean;
}

export interface SnapshotDropRequest {
  by: string;
  note?: string;
}

export interface SnapshotActionResponse {
  snapshot: Snapshot;
  decision?: string;
  ledger_error?: string;
}

export type SnapshotChangeKind = "added" | "withdrawn" | "regraded" | "changed";

export interface SnapshotChange {
  id: string;
  kind: SnapshotChangeKind;
  edge: boolean;
  type?: string;
  label?: string;
  from?: string;
  to?: string;
  was_grade?: string;
  now_grade?: string;
  fell?: boolean;
}

export interface SnapshotDiffCounts {
  added: number;
  withdrawn: number;
  regraded: number;
  changed: number;
  fell: number;
}

export interface SnapshotDiff {
  from: Snapshot;
  to: Snapshot;
  changes: SnapshotChange[];
  counts: SnapshotDiffCounts;
  next_cursor?: string;
  truncated?: boolean;
}

/* ------------------------------------------------------------------ health */

export interface DayCount {
  day: string;
  nodes: number;
  edges: number;
}

export interface ProducerGrowth {
  producer: string;
  nodes: number;
  edges: number;
  days?: DayCount[];
  peak_day?: string;
  peak: number;
  baseline_median: number;
  spike: boolean;
}

export interface GrowthHealthCheck {
  alert: boolean;
  producers?: ProducerGrowth[];
}

export interface NodeDegree {
  node_id: string;
  label: string;
  degree: number;
  hub: boolean;
}

export interface DegreeHealthCheck {
  alert: boolean;
  median_out: number;
  median_in: number;
  top_out?: NodeDegree[];
  top_in?: NodeDegree[];
}

export interface SupersessionDay {
  day: string;
  closed_facts: number;
  versions: number;
  retractions: number;
  total: number;
  spike: boolean;
}

export interface SupersessionHealth {
  alert: boolean;
  days?: SupersessionDay[];
}

export interface TemporalViolation {
  kind: string;
  subject: string;
  relation: string;
  edge_ids: string[];
  objects?: string[];
}

export interface TemporalInvariantCheck {
  alert: boolean;
  single_valued_types?: string[];
  violations?: TemporalViolation[];
}

export interface EmbedderStatus {
  configured: boolean;
  healthy: boolean;
  last_error?: string;
  failing_since?: string;
  last_success?: string;
  memories_without_vector: number;
}

export interface OntologyCoverageHealth {
  schema_id: string;
  declared_object_types: number;
  populated_object_types: number;
  declared_link_types: number;
  populated_link_types: number;
  coverage_ratio: number;
}

export interface FreshnessHealth {
  live_nodes: number;
  median_age_hours: number;
  max_age_hours: number;
}

export interface RecallLatencyHealth {
  sample_count: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
}

export interface TemporalCoverageHealth {
  entity_relations_total: number;
  active_relations: number;
  closed_relations: number;
  timed_relations: number;
  timed_relation_ratio: number;
  negative_relations: number;
  memory_supersedes_edges: number;
  predicate_counts?: Record<string, number>;
}

export interface GraphHealthReport {
  now: string;
  window_days: number;
  healthy: boolean;
  alerts: string[];
  growth: GrowthHealthCheck;
  degree: DegreeHealthCheck;
  supersession: SupersessionHealth;
  temporal: TemporalInvariantCheck;
  embedder: EmbedderStatus;
  ontology_coverage?: OntologyCoverageHealth;
  freshness?: FreshnessHealth;
  recall_latency?: RecallLatencyHealth;
  temporal_coverage?: TemporalCoverageHealth;
}

export interface BrainHealthSummary {
  healthy: boolean;
  checked_at: string;
  alerts: string[];
  loaded_graphs: number;
  active_follows: number;
  total_follows: number;
  ledger_decisions: number;
  graph_health?: GraphHealthReport;
  contract_tally?: ContractTally;
  errors?: string[];
}
