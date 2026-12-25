package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	alchemycdb "github.com/liliang-cn/alchemy/connectors/cortexdb"
	"github.com/liliang-cn/athanor/pkg/ontologies"
	"github.com/liliang-cn/athanor/pkg/rules"
	"github.com/liliang-cn/athanor/pkg/snapshots"
	"github.com/liliang-cn/cortexdb/v2/pkg/authz"
	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

// Built-in Streamable HTTP /mcp endpoint exposing read-only Athanor governance
// and brain inspection tools behind the server's standard scoped-key policy.

const mcpRecallOperation = "athanor.recall"

type mcpHealthInput struct {
	WindowDays int `json:"window_days,omitempty" jsonschema:"Health lookback window in days (0 uses default)"`
}

type mcpLoadsInput struct{}

type mcpDecisionsInput struct {
	Kind    string `json:"kind,omitempty" jsonschema:"Filter by decision kind (e.g. load, review, snapshot.take)"`
	Subject string `json:"subject,omitempty" jsonschema:"Filter by decision subject"`
	Actor   string `json:"actor,omitempty" jsonschema:"Filter by actor key id"`
	Limit   int    `json:"limit,omitempty" jsonschema:"Maximum number of decisions to return (default 20, max 200)"`
}

type mcpOntologiesInput struct {
	Lineage string `json:"lineage,omitempty" jsonschema:"Optional ontology lineage filter"`
}

type mcpRulesInput struct {
	Lineage      string `json:"lineage,omitempty" jsonschema:"Optional rule lineage filter"`
	State        string `json:"state,omitempty" jsonschema:"Optional rule state filter (draft, published, retired)"`
	Rule         string `json:"rule,omitempty" jsonschema:"Optional rule id filter for recent firings"`
	FiringsLimit int    `json:"firings_limit,omitempty" jsonschema:"Maximum number of recent firings to include (default 20)"`
}

type mcpSnapshotsInput struct {
	State string `json:"state,omitempty" jsonschema:"Optional snapshot state filter (kept, dropped)"`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum number of snapshots to return (default 50, max 500)"`
}

type mcpSnapshotDiffInput struct {
	From      string   `json:"from" jsonschema:"Source snapshot name"`
	To        string   `json:"to" jsonschema:"Target snapshot name"`
	Limit     int      `json:"limit,omitempty" jsonschema:"Maximum number of diff entries per page"`
	Cursor    string   `json:"cursor,omitempty" jsonschema:"Pagination cursor from a previous diff response"`
	NodeTypes []string `json:"node_types,omitempty" jsonschema:"Optional node types filter"`
	EdgeTypes []string `json:"edge_types,omitempty" jsonschema:"Optional edge types filter"`
}

type mcpRecallInput struct {
	Query         string `json:"query" jsonschema:"Query string to recall from the brain"`
	TopKMemories  int    `json:"top_k_memories,omitempty" jsonschema:"Maximum episodic memory hits"`
	TopKKnowledge int    `json:"top_k_knowledge,omitempty" jsonschema:"Maximum durable knowledge hits"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"Optional RAG namespace filter"`
	Collection    string `json:"collection,omitempty" jsonschema:"Optional vector collection filter"`
	MinGrade      string `json:"min_grade,omitempty" jsonschema:"Minimum knowledge grade filter (e.g. verified, asserted)"`
	RetrievalMode string `json:"retrieval_mode,omitempty" jsonschema:"Retrieval mode (auto, lexical, vector, graph, ppr)"`
	MaxHops       int    `json:"max_hops,omitempty" jsonschema:"Maximum graph traversal hops"`
	Detail        string `json:"detail,omitempty" jsonschema:"Detail level: full or index"`
}

// mcpHandler builds the Streamable HTTP MCP handler mounted at /mcp behind
// s.requireKey and attaches the resolved authz.Key to each request's context
// so tools enforce the same clearance and row confinement as REST routes.
func (s *Server) mcpHandler() http.Handler {
	srv := s.newMCPServer()
	streamable := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return srv
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
	})
	return s.requireKey(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, code, msg := s.requestKey(r)
		if code != 0 {
			httpError(w, code, msg)
			return
		}
		streamable.ServeHTTP(w, r.WithContext(withCallerKey(r.Context(), key)))
	}))
}

func (s *Server) newMCPServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "athanor",
		Version: "1.0.0",
	}, nil)

	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool[mcpHealthInput, any](srv, &mcp.Tool{
		Name:        "athanor_health",
		Description: "Return Athanor brain health diagnostics including graph health, contract tally, loaded graphs, active LiveDB follows, and ledger decision counts.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpHealthInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(healthOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		return nil, s.brainHealth(ctx, in.WindowDays), nil
	})

	mcp.AddTool[mcpLoadsInput, any](srv, &mcp.Tool{
		Name:        "athanor_loads",
		Description: "List loaded graphs in the Athanor brain, newest first.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ mcpLoadsInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation("athanor.loads", authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		runs, err := alchemycdb.New(s.db, alchemycdb.Options{}).Runs(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("list loads: %w", err)
		}
		return nil, map[string]any{"loads": runs, "count": len(runs)}, nil
	})

	mcp.AddTool[mcpDecisionsInput, any](srv, &mcp.Tool{
		Name:        "athanor_decisions",
		Description: "List recent Athanor decision ledger entries with optional kind, subject, actor, and limit filters.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpDecisionsInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(ledgerOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = ledgerDefaultLimit
		}
		if limit > ledgerMaxLimit {
			limit = ledgerMaxLimit
		}
		q := ledgerQuery{
			Kind:    ledgerTrim(in.Kind),
			Subject: ledgerTrim(in.Subject),
			Actor:   ledgerTrim(in.Actor),
			Limit:   limit,
		}
		if actor, confined := ledgerConfinement(key); confined {
			if actor == "" || (q.Actor != "" && q.Actor != actor) {
				return nil, map[string]any{"decisions": []cortexdb.DecisionRecord{}, "count": 0}, nil
			}
			q.Actor = actor
		}
		recs, err := s.readLedger(ctx, q)
		if err != nil {
			return nil, nil, err
		}
		return nil, map[string]any{"decisions": recs, "count": len(recs)}, nil
	})

	mcp.AddTool[mcpOntologiesInput, any](srv, &mcp.Tool{
		Name:        "athanor_ontologies",
		Description: "List ontology versions and current published version per lineage.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpOntologiesInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(ontologyOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		store, err := s.ontologies()
		if err != nil {
			return nil, nil, err
		}
		lineage := strings.TrimSpace(in.Lineage)
		versions, err := store.List(ctx, lineage)
		if err != nil {
			return nil, nil, err
		}
		current := map[string]string{}
		for _, v := range versions {
			if v.State == ontologies.Published {
				current[v.Lineage] = v.ID
			}
		}
		return nil, map[string]any{
			"versions": versions,
			"count":    len(versions),
			"current":  current,
		}, nil
	})

	mcp.AddTool[mcpRulesInput, any](srv, &mcp.Tool{
		Name:        "athanor_rules",
		Description: "List declared rules and recent rule firings.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpRulesInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(ruleOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		store, err := s.rules()
		if err != nil {
			return nil, nil, err
		}
		declared, err := store.List(ctx, strings.TrimSpace(in.Lineage), rules.State(strings.TrimSpace(in.State)))
		if err != nil {
			return nil, nil, err
		}
		firingsLimit := in.FiringsLimit
		if firingsLimit <= 0 {
			firingsLimit = 20
		}
		firings, err := store.Firings(ctx, strings.TrimSpace(in.Rule), firingsLimit)
		if err != nil {
			return nil, nil, err
		}
		return nil, map[string]any{
			"rules":   declared,
			"firings": firings,
		}, nil
	})

	mcp.AddTool[mcpSnapshotsInput, any](srv, &mcp.Tool{
		Name:        "athanor_snapshots",
		Description: "List named bitemporal graph snapshots.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSnapshotsInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(snapshotOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		store, err := s.snapshots()
		if err != nil {
			return nil, nil, err
		}
		limit := in.Limit
		if limit <= 0 {
			limit = snapshotDefaultLimit
		}
		if limit > snapshotMaxLimit {
			limit = snapshotMaxLimit
		}
		q := snapshots.ListQuery{
			State: snapshots.State(ledgerTrim(in.State)),
			Limit: limit,
		}
		if actor, confined := ledgerConfinement(key); confined {
			if actor == "" {
				return nil, map[string]any{"snapshots": []snapshots.Snapshot{}, "count": 0}, nil
			}
			q.Actor = actor
		}
		list, err := store.List(ctx, q)
		if err != nil {
			return nil, nil, err
		}
		return nil, map[string]any{"snapshots": list, "count": len(list)}, nil
	})

	mcp.AddTool[mcpSnapshotDiffInput, any](srv, &mcp.Tool{
		Name:        "athanor_snapshot_diff",
		Description: "Compare two named graph snapshots and return added/removed nodes and edges.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpSnapshotDiffInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(snapshotOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		from, to := ledgerTrim(in.From), ledgerTrim(in.To)
		if from == "" || to == "" {
			return nil, nil, errors.New("from and to snapshot names are both required")
		}
		store, err := s.snapshots()
		if err != nil {
			return nil, nil, err
		}
		for _, name := range []string{from, to} {
			snap, err := store.Get(ctx, name)
			if err != nil {
				if errors.Is(err, snapshots.ErrNotFound) {
					return nil, nil, errors.New(notFoundSnapshot)
				}
				return nil, nil, err
			}
			if !maySee(key, snap) {
				return nil, nil, errors.New(notFoundSnapshot)
			}
		}
		limit := in.Limit
		if limit <= 0 {
			limit = snapshotDefaultLimit
		}
		if limit > snapshotMaxLimit {
			limit = snapshotMaxLimit
		}
		diff, err := store.Diff(ctx, from, to, snapshots.DiffOptions{
			Limit:     limit,
			Cursor:    ledgerTrim(in.Cursor),
			NodeTypes: in.NodeTypes,
			EdgeTypes: in.EdgeTypes,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, diff, nil
	})

	mcp.AddTool[mcpRecallInput, any](srv, &mcp.Tool{
		Name:        "athanor_recall",
		Description: "Recall fused episodic memory, durable knowledge, and graph context from the Athanor brain.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mcpRecallInput) (*mcp.CallToolResult, any, error) {
		key := callerKey(ctx)
		if err := key.AuthorizeOperation(mcpRecallOperation, authz.Method{Access: authz.Read}); err != nil {
			return nil, nil, err
		}
		query := strings.TrimSpace(in.Query)
		if query == "" {
			return nil, nil, errors.New("query is required")
		}
		req := cortexdb.KnowledgeMemoryRecallRequest{
			Query:         query,
			TopKMemories:  in.TopKMemories,
			TopKKnowledge: in.TopKKnowledge,
			Namespace:     strings.TrimSpace(in.Namespace),
			Collection:    strings.TrimSpace(in.Collection),
			MinGrade:      strings.TrimSpace(in.MinGrade),
			RetrievalMode: strings.TrimSpace(in.RetrievalMode),
			MaxHops:       in.MaxHops,
			Detail:        strings.TrimSpace(in.Detail),
		}
		// Enforce scoped key row confinement on recall requests.
		if !key.Scope.IsZero() {
			if key.Scope.UserID != "" {
				req.UserID = key.Scope.UserID
			}
			if key.Scope.MemoryScope != "" {
				req.Scope = key.Scope.MemoryScope
			}
			if key.Scope.Namespace != "" {
				if req.Namespace != "" && req.Namespace != key.Scope.Namespace {
					return nil, nil, fmt.Errorf("namespace %q is outside this key's scope", req.Namespace)
				}
				req.Namespace = key.Scope.Namespace
			}
			if key.Scope.Collection != "" {
				if req.Collection != "" && req.Collection != key.Scope.Collection {
					return nil, nil, fmt.Errorf("collection %q is outside this key's scope", req.Collection)
				}
				req.Collection = key.Scope.Collection
			}
		}
		resp, err := s.db.KnowledgeMemory().Recall(ctx, req)
		if err != nil {
			return nil, nil, err
		}
		return nil, resp, nil
	})

	return srv
}
