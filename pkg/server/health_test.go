package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/liliang-cn/alchemy/pkg/cache"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
)

func TestBrainHealthEmptyAndPopulatedOverRESTAndGRPC(t *testing.T) {
	h, f := followHarness(t)
	c := athanorv1.NewAthanorClient(h.conn)

	// Unauthenticated callers are denied on both doors.
	if code, _ := h.do(http.MethodGet, "/athanor/health", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("GET /athanor/health without key answered %d, want 401", code)
	}
	if _, err := c.BrainHealth(context.Background(), &athanorv1.BrainHealthRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("BrainHealth without key answered %v, want Unauthenticated", err)
	}
	if code, _ := h.do(http.MethodPost, "/athanor/health", "op-secret", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /athanor/health answered %d, want 405", code)
	}

	// Fresh/empty brain succeeds cleanly for a read-only key.
	code, body := h.do(http.MethodGet, "/athanor/health", "ro-secret", "")
	if code != http.StatusOK {
		t.Fatalf("GET /athanor/health on fresh brain answered %d: %s", code, body)
	}
	var summary BrainHealthSummary
	if err := json.Unmarshal([]byte(body), &summary); err != nil {
		t.Fatalf("unmarshal health: %v (%s)", err, body)
	}
	if len(summary.Errors) != 0 || summary.GraphHealth == nil || summary.ContractTally == nil {
		t.Fatalf("fresh health summary incomplete: %+v", summary)
	}
	if summary.LoadedGraphs != 0 || summary.ActiveFollows != 0 {
		t.Fatalf("fresh brain counts: loads=%d follows=%d", summary.LoadedGraphs, summary.ActiveFollows)
	}

	// Load one graph and start one active LiveDB follow, then inspect both doors.
	jobID := uploadAndCreate(t, h)
	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID, Load: "health-load"}); err != nil {
		t.Fatalf("Load: %v", err)
	}
	follow, err := c.StartLivedbFollow(asKey("op-secret"), &athanorv1.StartLivedbFollowRequest{Plan: "plan-1", Dsn: livedbDSN})
	if err != nil {
		t.Fatalf("StartLivedbFollow: %v", err)
	}
	f.awaitRun(t)

	// REST check with window_days query parameter.
	code, body = h.do(http.MethodGet, "/athanor/health?window_days=7", "ro-secret", "")
	if code != http.StatusOK {
		t.Fatalf("GET /athanor/health after load answered %d: %s", code, body)
	}
	var populated BrainHealthSummary
	if err := json.Unmarshal([]byte(body), &populated); err != nil {
		t.Fatalf("unmarshal populated health: %v (%s)", err, body)
	}
	if populated.LoadedGraphs != 1 || populated.ActiveFollows != 1 || populated.TotalFollows != 1 || populated.LedgerDecisions < 1 {
		t.Fatalf("populated REST health = %+v", populated)
	}
	if populated.GraphHealth == nil || populated.GraphHealth.WindowDays != 7 {
		t.Fatalf("window_days was not propagated: %+v", populated.GraphHealth)
	}

	// gRPC check.
	grpcResp, err := c.BrainHealth(asKey("ro-secret"), &athanorv1.BrainHealthRequest{WindowDays: 14})
	if err != nil {
		t.Fatalf("BrainHealth gRPC: %v", err)
	}
	if grpcResp.GetLoadedGraphs() != 1 || grpcResp.GetActiveFollows() != 1 || grpcResp.GetTotalFollows() != 1 || grpcResp.GetLedgerDecisions() < 1 {
		t.Fatalf("BrainHealth gRPC = %+v", grpcResp)
	}
	if len(grpcResp.GetGraphHealthJson()) == 0 || len(grpcResp.GetContractTallyJson()) == 0 || grpcResp.GetCheckedAt() == "" {
		t.Fatalf("BrainHealth gRPC missing JSON payloads: %+v", grpcResp)
	}

	if _, err := c.StopLivedbFollow(asKey("op-secret"), &athanorv1.StopLivedbFollowRequest{Id: follow.GetId()}); err != nil {
		t.Fatalf("StopLivedbFollow: %v", err)
	}
	f.awaitRunReturn(t)
}

func TestDefaultRunnerWiresExtractionCacheOptions(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		opts func(dir string) Options
	}{
		{
			name: "default capacity",
			opts: func(dir string) Options {
				return Options{DBPath: filepath.Join(dir, "brain.db"), Spool: dir}
			},
		},
		{
			name: "custom capacity",
			opts: func(dir string) Options {
				return Options{DBPath: filepath.Join(dir, "brain.db"), Spool: dir, CacheCapacity: 128}
			},
		},
		{
			name: "disabled",
			opts: func(dir string) Options {
				return Options{DBPath: filepath.Join(dir, "brain.db"), Spool: dir, CacheCapacity: -1}
			},
		},
		{
			name: "explicit cache",
			opts: func(dir string) Options {
				return Options{DBPath: filepath.Join(dir, "brain.db"), Spool: dir, Cache: cache.NewMemory(64)}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := New(ctx, tc.opts(t.TempDir()))
			if err != nil {
				t.Fatalf("New(%s): %v", tc.name, err)
			}
			_ = srv.Close()
		})
	}
}
