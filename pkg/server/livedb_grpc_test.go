package server

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/liliang-cn/athanor/pkg/livedb"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
)

// The live-database workflow over gRPC is the REST door's under another
// spelling: the same clearance per act, the same refusals, and no credential
// in any answer.

func TestALivedbPlanIsProposedSignedAndRunOverGRPC(t *testing.T) {
	h, f := livedbHarness(t)
	c := athanorv1.NewAthanorClient(h.conn)

	p, err := c.ProposeLivedbPlan(asKey("op-secret"), &athanorv1.ProposeLivedbPlanRequest{Driver: "postgres", Dsn: livedbDSN, Tables: []string{"customers"}, OptionsJson: []byte(`{"by":"someone-else","scan_text":true}`)})
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	if p.GetId() != "plan-1" || p.GetHash() != "sha256:abcdef" || p.GetState() != "signed" {
		t.Fatalf("plan = %+v", p)
	}
	if strings.Contains(string(p.GetPlanJson()), livedbPassword_) {
		t.Fatalf("the credential came back in the plan: %s", p.GetPlanJson())
	}
	var plan livedb.Plan
	if err := json.Unmarshal(p.GetPlanJson(), &plan); err != nil || plan.Source.Redacted == "" {
		t.Fatalf("plan_json = %s (%v)", p.GetPlanJson(), err)
	}
	if f.opts.By != "operator" || !f.opts.ScanText || f.actor != "operator" || len(f.source.Tables) != 1 {
		t.Fatalf("store saw by=%q scan=%v actor=%q source=%+v", f.opts.By, f.opts.ScanText, f.actor, f.source)
	}

	if _, err := c.SignLivedbPlan(asKey("op-secret"), &athanorv1.SignLivedbPlanRequest{Id: "plan-1", Hash: "sha256:abcdef", By: "liliang", Note: "read it"}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if f.signBy != "liliang" || f.hash != "sha256:abcdef" {
		t.Fatalf("signed by %q over %q", f.signBy, f.hash)
	}

	run, err := c.RunLivedbPlan(asKey("op-secret"), &athanorv1.RunLivedbPlanRequest{Plan: "plan-1", Dsn: livedbDSN})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if run.GetId() != "run-9" || run.GetRowsRead() != 12 || f.runBy != "operator" || f.run.Retrieval == nil || *f.run.Retrieval {
		t.Fatalf("run = %+v, store saw by=%q retrieval=%v", run, f.runBy, f.run.Retrieval)
	}

	runs, err := c.ListLivedbRuns(asKey("ro-secret"), &athanorv1.ListLivedbRunsRequest{Plan: "plan-1"})
	if err != nil || len(runs.GetRuns()) != 1 {
		t.Fatalf("runs = %+v (%v)", runs, err)
	}
	plans, err := c.ListLivedbPlans(asKey("ro-secret"), &athanorv1.ListLivedbPlansRequest{State: "signed"})
	if err != nil || len(plans.GetPlans()) != 1 || f.query.State != livedb.Signed {
		t.Fatalf("plans = %+v (%v)", plans, err)
	}
}

func TestTheLivedbGRPCDoorKeepsThePolicyAndItsRefusals(t *testing.T) {
	h, f := livedbHarness(t)
	c := athanorv1.NewAthanorClient(h.conn)

	if _, err := c.GetLivedbPlan(asKey("ro-secret"), &athanorv1.GetLivedbPlanRequest{Id: "plan-1"}); err != nil {
		t.Fatalf("a reader could not read a plan: %v", err)
	}
	for name, call := range map[string]func() error{
		"propose": func() error {
			_, err := c.ProposeLivedbPlan(asKey("ro-secret"), &athanorv1.ProposeLivedbPlanRequest{Driver: "postgres", Dsn: livedbDSN})
			return err
		},
		"sign": func() error {
			_, err := c.SignLivedbPlan(asKey("ro-secret"), &athanorv1.SignLivedbPlanRequest{Id: "plan-1", Hash: "h"})
			return err
		},
		"run": func() error {
			_, err := c.RunLivedbPlan(asKey("ro-secret"), &athanorv1.RunLivedbPlanRequest{Plan: "plan-1", Dsn: livedbDSN})
			return err
		},
		"amend": func() error {
			_, err := c.AmendLivedbPlan(asKey("ro-secret"), &athanorv1.AmendLivedbPlanRequest{Id: "plan-1", ChangesJson: []byte(`[]`)})
			return err
		},
	} {
		if status.Code(call()) != codes.PermissionDenied {
			t.Fatalf("a reader could %s", name)
		}
	}

	f.err = livedb.ErrUnsigned
	if _, err := c.RunLivedbPlan(asKey("op-secret"), &athanorv1.RunLivedbPlanRequest{Plan: "plan-1", Dsn: livedbDSN}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("an unsigned run answered %v", err)
	}
	f.err = livedb.ErrNoPlan
	if _, err := c.GetLivedbPlan(asKey("ro-secret"), &athanorv1.GetLivedbPlanRequest{Id: "nope"}); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown plan answered %v", err)
	}
	f.err = fmtWrap(&dsnError{dsn: livedbDSN})
	_, err := c.RunLivedbPlan(asKey("op-secret"), &athanorv1.RunLivedbPlanRequest{Plan: "plan-1", Dsn: livedbDSN})
	if status.Code(err) != codes.Internal || strings.Contains(err.Error(), livedbPassword_) {
		t.Fatalf("a driver error answered %v", err)
	}
	f.err = nil

	h.srv.opts.LiveDBHosts = []string{"db.elsewhere"}
	if _, err := c.ProposeLivedbPlan(asKey("op-secret"), &athanorv1.ProposeLivedbPlanRequest{Driver: "postgres", Dsn: livedbDSN}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a host off the list answered %v", err)
	}
	if _, err := c.RunLivedbPlan(asKey("op-secret"), &athanorv1.RunLivedbPlanRequest{Plan: "plan-1", Dsn: livedbDSN}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a run off the list answered %v", err)
	}
}

type dsnError struct{ dsn string }

func (e *dsnError) Error() string { return "dial " + e.dsn + ": connection refused" }
