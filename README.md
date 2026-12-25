# Athanor

[CortexDB](https://github.com/liliang-cn/cortexdb) and [alchemy](https://github.com/liliang-cn/alchemy) behind one governed door: files and live databases enter under versioned vocabularies and signed column policies, disagreements stop for human review, and every surviving fact lands in the brain with full provenance, grade (`verified` / `self_consistent` / `asserted` / `refused`), and audit trail.

Self-hosted inside your network. Models are supplied per job; no vendor hosts or API keys are stored.

```
gRPC :47831  ──► alchemy.v1 (extract · verify · diff) + athanor.v1 (governance) + cortexdb.v1 (brain)
HTTP :47832  ──► /v1/* · /athanor/* · /brain/* · /ui/ (review) · /graph/ (live graph) · /metrics
                  └─ one key file · one decision ledger · content-addressed extraction cache
```

## Quickstart

```sh
go build ./cmd/athanor
./athanor -db ./brain.db -keys ./keys.json
```

- Existing CortexDB clients work unchanged via `CORTEXDB_REMOTE=127.0.0.1:47831`.
- See [deploy/keys.example.json](deploy/keys.example.json) for scoped read/write key policy, and `deploy/` for systemd, Docker, and `deploy/push user@host`.

## End-to-End Flow

```sh
K='Authorization: Bearer <operator-key>'
B='http://127.0.0.1:47832'

# 1. Upload & extract under a vocabulary
curl -H "$K" -H 'Content-Type: application/octet-stream' --data-binary @runbook.md \
  "$B/v1/sources?name=runbook.md&kind=SOURCE_KIND_DOCUMENT&media_type=text/markdown"
curl -H "$K" -d '{"source_ids":["<id>"],"ontology":"<json>","part":"prose","models":{"llm":{"name":"…","endpoint":"…","api_key":"…"}}}' \
  "$B/v1/jobs"

# 2. If held for conflict/review, resolve at http://127.0.0.1:47832/ui/

# 3. Load finished graph into the brain (held jobs are refused)
curl -H "$K" -d '{"job":"<id>","load":"runbook"}' "$B/athanor/loads"

# 4. Inspect health, contract tally, and decision ledger
curl -H "$K" "$B/athanor/health"
curl -H "$K" -d '{}' "$B/brain/v1/tools/contract_tally"
curl -H "$K" "$B/athanor/decisions?limit=20"
```

## Governance Workflows (REST & `athanor.v1` gRPC)

All governance actions run through one implementation, one key policy, and record into the decision ledger (`GET /athanor/decisions`).

| Domain | REST (`/athanor/…`) | gRPC (`athanor.v1.Athanor`) | Notes |
|---|---|---|---|
| **Loads** | `POST/GET /loads`, `DELETE /loads/{name}` | `Load`, `ListLoads`, `DropLoad` | Refuses held/running jobs; drops require `by` + `why` |
| **Assertions** | `POST /assertions` | `alchemy.v1.Assert` | Human-authored facts + explicit `supersedes` retirements |
| **Ontologies** | `POST/GET /ontologies`, `/ontologies/current`, `/{id}:propose`, `/{id}:approve`, `/{id}:publish` | `DraftOntology`, `GetOntology`, `CurrentOntology`, `ListOntologies`, `ProposeOntology`, `ApproveOntology`, `PublishOntology` | Versioned lineages (`name@N`); one published per lineage; retired versions kept intact |
| **Rules** | `POST/GET /rules`, `/rules/current`, `/rules/firings`, `/{id}:publish`, `/{id}:apply` | `DraftRule`, `PublishRule`, `ListRules`, `ApplyRule` | Horn clauses (`IF … THEN …`); supports `dry_run`; derived edges graded `self_consistent` |
| **LiveDB & CDC** | `POST/GET /livedb/plans`, `PATCH /livedb/plans/{id}`, `POST /livedb/plans/{id}/signature`, `POST/GET /livedb/runs`, `POST/GET/DELETE /livedb/follows`, `POST /livedb/unmask` | `ProposeLivedbPlan`, `AmendLivedbPlan`, `SignLivedbPlan`, `GetLivedbPlan`, `ListLivedbPlans`, `RunLivedbPlan`, `ListLivedbRuns`, `StartLivedbFollow`, `ListLivedbFollows`, `StopLivedbFollow` | Propose → amend masking → sign plan hash → run / real-time CDC follow; DSN never stored; gated by `ATHANOR_LIVEDB_HOSTS` |
| **Snapshots** | `POST/GET /snapshots`, `GET /snapshots/diff`, `POST /snapshots/{name}:drop` | `TakeSnapshot`, `ListSnapshots`, `DiffSnapshots` | Zero-copy bitemporal markers; diff highlights `added`, `withdrawn`, `regraded`, `changed` |
| **Health & Ledger** | `GET /health`, `GET /decisions`, `GET /decisions/{id}` | `BrainHealth` | Combines CortexDB `GraphHealth`, `ContractTally`, active follows, loads, and decision lineage |

### Key Guarantees & Boundaries

- **Credentials & PII**: LiveDB credentials travel per request and are scrubbed from logs/errors. Masked values leave as vault tokens; unmasking requires separate `athanor.livedb.unmask` clearance and a logged reason.
- **Extraction Cache**: Default in-memory content-addressed cache (`4096` entries, configurable via `Options.Cache` / `Options.CacheCapacity`) prevents paying twice for unchanged chunks.
- **Explicit Limits**:
  - LiveDB CDC follows are at-least-once and only stream tables carried by the database publication.
  - Snapshots cover the bitemporal property graph at the moment taken (no backdating, no destructive restore; `vacuum_graph` can prune history older than its cutoff).
  - Row confinement by `user_id` applies to ledger entries and snapshots, not the shared property graph.

## Layout

| Path | Role |
|---|---|
| `pkg/server` | Unified gRPC + HTTP server, key authz, ledger hooks, health, embedded UI |
| `proto/athanor/v1` | Governance gRPC contract (`make proto` to regenerate) |
| `pkg/ontologies` | Versioned vocabulary workflow |
| `pkg/rules` | Governed Horn-clause rule workflow |
| `pkg/livedb` | Schema classification, signed masking plans, sync runs, and CDC follows |
| `pkg/snapshots` | Named bitemporal snapshots and grade-aware diffs |
| `web/` | Frontend console (`make ui` builds into `pkg/server/web_dist`) |
| `deploy/` | Systemd unit, Dockerfile, compose, example keys |

## License

MIT
