package server

import (
	"time"

	"github.com/liliang-cn/alchemy/pkg/cache"
	"github.com/liliang-cn/alchemy/pkg/service"
	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

// Options is what an operator says about one Athanor. Everything else is
// decided here or inherited from the two projects underneath.
type Options struct {
	// DBPath is the brain: a SQLite file, or a postgres:// DSN. The DSN
	// decides the backend, exactly as it does for cortexdb.Open.
	DBPath string

	// GRPCAddr serves alchemy.v1 and cortexdb.v1 on one listener. Existing
	// CortexDB clients — the MCP server in remote mode, the typed clients —
	// point CORTEXDB_REMOTE here and need no change.
	GRPCAddr string
	// HTTPAddr serves the REST translation of both, the review UI, the live
	// graph, the metrics, and Athanor's own pages.
	HTTPAddr string

	// KeyFile is the scoped-key policy, shared by every door. Token is the
	// legacy single-key shape. Both are authz.Resolve's arguments, so the rule
	// is CortexDB's: a key file, when present, is the entire policy.
	KeyFile string
	Token   string

	// BackupDir confines AdminService.Backup. Empty is the directory holding
	// DBPath.
	BackupDir string
	// Spool is where uploaded sources are written while a job runs. Empty is
	// the OS temporary directory.
	Spool string
	// JobCapacity bounds how many jobs the in-memory store admits. Zero takes
	// alchemy's default.
	JobCapacity int

	// LiveDBHosts confines which databases pkg/livedb may dial, as host or
	// host:port entries. Empty is unconfined, which is the right default for a
	// single-operator deployment and the wrong one for a shared Athanor.
	LiveDBHosts []string

	// Embedder, when set, is the brain's. Nil is lexical mode, which is a
	// supported path and the one the review pipeline's own connector refuses
	// to bypass: it never lets the store embed what alchemy did not.
	Embedder cortexdb.Embedder

	// VaultPath is where the originals of reversible treatments live: a
	// SQLite file of its own, beside the brain by default and never inside
	// it. That separation is the product's claim made physical — a masked
	// value in the graph is a token, the value it stands for is here, on this
	// machine, and a copy of the brain carries neither.
	VaultPath string
	// VaultKeyFile holds the key the vault encrypts under: 32 raw bytes or 64
	// hex characters. There is no vault without it, and there is no
	// generated-for-you key, because a key sitting beside the file it opens
	// is not a key. A deployment with no key signs no plan holding a
	// reversible treatment — it is refused, with the columns named, rather
	// than quietly made irreversible.
	VaultKeyFile string
	// VaultTenant separates one deployment's tokens from another's when a
	// vault file is shared. Empty is "athanor".
	VaultTenant string

	// Runner replaces the extraction pipeline. Nil is the real one; a test
	// supplies one that returns what it says, so nothing here needs a model.
	Runner service.Runner

	// Cache is alchemy's content-addressed extraction cache. When nil and
	// CacheCapacity >= 0, New instantiates an in-process LRU cache (default
	// 4096 entries) so Athanor avoids paying twice for identical chunks. Set
	// CacheCapacity < 0 to disable caching.
	Cache cache.Cache
	// CacheCapacity bounds the default in-process extraction cache. Zero takes
	// the default (4096); negative disables caching when Cache is nil.
	CacheCapacity int

	// Webhook configures operational event notifications (review holds,
	// LiveDB schema drift, brain health alerts, and test pings). Empty URL
	// disables webhook delivery.
	Webhook WebhookConfig

	// SnapshotEvery, when > 0, runs a background scheduler that periodically
	// takes a named snapshot (`auto-YYYYMMDD-HHMMSS`) signed by
	// "athanor-scheduler". Zero disables scheduled snapshots.
	SnapshotEvery time.Duration
}

const defaultCacheCapacity = 4096

func (o Options) withDefaults() Options {
	if o.GRPCAddr == "" {
		o.GRPCAddr = "127.0.0.1:47831"
	}
	if o.HTTPAddr == "" {
		o.HTTPAddr = "127.0.0.1:47832"
	}
	return o
}
