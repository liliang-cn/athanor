package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	alchemycdb "github.com/liliang-cn/alchemy/connectors/cortexdb"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
	"github.com/liliang-cn/cortexdb/v2/pkg/authz"
	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
	"github.com/liliang-cn/cortexdb/v2/pkg/graph"
)

// healthOperation is the key-policy operation for brain health diagnostics,
// shared by GET /athanor/health and athanor.v1 BrainHealth.
const healthOperation = "athanor.health"

// BrainHealthSummary combines CortexDB's structural graph health, knowledge
// contract tally, loaded graphs, active LiveDB follows, and ledger summary.
type BrainHealthSummary struct {
	Healthy         bool                        `json:"healthy"`
	CheckedAt       time.Time                   `json:"checked_at"`
	Alerts          []string                    `json:"alerts"`
	LoadedGraphs    int                         `json:"loaded_graphs"`
	ActiveFollows   int                         `json:"active_follows"`
	TotalFollows    int                         `json:"total_follows"`
	LedgerDecisions int                         `json:"ledger_decisions"`
	GraphHealth     *cortexdb.GraphHealthReport `json:"graph_health,omitempty"`
	ContractTally   *cortexdb.ContractTally     `json:"contract_tally,omitempty"`
	Errors          []string                    `json:"errors,omitempty"`
}

func (s *Server) brainHealth(ctx context.Context, windowDays int) BrainHealthSummary {
	summary := BrainHealthSummary{
		Healthy:   true,
		CheckedAt: time.Now().UTC(),
		Alerts:    []string{},
	}

	opts := cortexdb.GraphHealthOptions{}
	if windowDays > 0 {
		opts.WindowDays = windowDays
	}
	if report, err := s.db.GraphHealth(ctx, opts); err != nil {
		summary.Healthy = false
		summary.Errors = append(summary.Errors, "graph_health: "+err.Error())
	} else if report != nil {
		summary.GraphHealth = report
		summary.Healthy = report.Healthy
		if len(report.Alerts) > 0 {
			summary.Alerts = append(summary.Alerts, report.Alerts...)
		}
	}

	if tally, err := s.db.ContractTally(ctx); err != nil {
		summary.Healthy = false
		summary.Errors = append(summary.Errors, "contract_tally: "+err.Error())
	} else {
		summary.ContractTally = &tally
	}

	if runs, err := alchemycdb.New(s.db, alchemycdb.Options{}).Runs(ctx); err != nil {
		summary.Healthy = false
		summary.Errors = append(summary.Errors, "loads: "+err.Error())
	} else {
		summary.LoadedGraphs = len(runs)
	}

	if s.follows != nil {
		follows := s.follows.list()
		summary.TotalFollows = len(follows)
		for _, f := range follows {
			if f.State == livedbFollowRunning {
				summary.ActiveFollows++
			}
		}
	}

	if decisions, err := s.db.Graph().ListNodes(ctx, &graph.GraphFilter{NodeTypes: []string{cortexdb.DecisionNodeType}}); err != nil {
		summary.Healthy = false
		summary.Errors = append(summary.Errors, "ledger: "+err.Error())
	} else {
		summary.LedgerDecisions = len(decisions)
	}

	if len(summary.Alerts) > 0 {
		s.emitHealthAlerts(summary)
	}
	return summary
}

// handleHealth serves GET /athanor/health behind s.requireKey and read-key
// authorization.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpError(w, http.StatusMethodNotAllowed, "GET /athanor/health reports brain health diagnostics")
		return
	}
	key, code, msg := s.requestKey(r)
	if code != 0 {
		httpError(w, code, msg)
		return
	}
	if err := key.AuthorizeOperation(healthOperation, authz.Method{Access: authz.Read}); err != nil {
		httpError(w, http.StatusForbidden, err.Error())
		return
	}
	windowDays := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("window_days")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			windowDays = n
		}
	}
	writeJSON(w, http.StatusOK, s.brainHealth(r.Context(), windowDays))
}

func (a athanorService) BrainHealth(ctx context.Context, req *athanorv1.BrainHealthRequest) (*athanorv1.BrainHealthResponse, error) {
	summary := a.s.brainHealth(ctx, int(req.GetWindowDays()))
	resp := &athanorv1.BrainHealthResponse{
		Healthy:         summary.Healthy,
		CheckedAt:       stamp(summary.CheckedAt),
		Alerts:          summary.Alerts,
		LoadedGraphs:    int64(summary.LoadedGraphs),
		ActiveFollows:   int64(summary.ActiveFollows),
		TotalFollows:    int64(summary.TotalFollows),
		LedgerDecisions: int64(summary.LedgerDecisions),
		Errors:          summary.Errors,
	}
	if summary.GraphHealth != nil {
		b, err := json.Marshal(summary.GraphHealth)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "marshal graph_health: %v", err)
		}
		resp.GraphHealthJson = b
	}
	if summary.ContractTally != nil {
		b, err := json.Marshal(summary.ContractTally)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "marshal contract_tally: %v", err)
		}
		resp.ContractTallyJson = b
	}
	return resp, nil
}
