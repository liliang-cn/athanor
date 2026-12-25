package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/liliang-cn/athanor/pkg/livedb"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
	"github.com/liliang-cn/cortexdb/v2/pkg/importflow"
)

// The live-database workflow over gRPC: the same store, the same allow-list,
// the same redaction and scrubbing as the REST doors in livedb.go and
// livedb_follows.go.

func livedbStatus(err error, dsn string) error {
	switch {
	case errors.Is(err, livedb.ErrNoPlan):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, livedb.ErrUnsigned), errors.Is(err, livedb.ErrNotDraft), errors.Is(err, livedb.ErrStaleHash):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, livedb.ErrWrongSource), errors.Is(err, livedb.ErrNoVault):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, livedbScrub(err.Error(), dsn))
	}
}

func (a athanorService) livedbStore() (livedbStore, error) {
	store, err := a.s.livedb()
	if err != nil {
		return nil, status.Error(codes.Unavailable, "the live-database store is not available on this server: "+err.Error())
	}
	return store, nil
}

func livedbPlanProto(p livedb.Plan) (*athanorv1.LivedbPlan, error) {
	p = livedbRedact(p)
	b, err := json.Marshal(p)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &athanorv1.LivedbPlan{Id: p.ID, SourceKey: p.SourceKey, State: string(p.State), Hash: p.Hash, PlanJson: b}, nil
}

func livedbRunProto(r livedb.RunReport) *athanorv1.LivedbRun {
	return &athanorv1.LivedbRun{
		Id: r.ID, Plan: r.Plan, RowsRead: int64(r.RowsRead), Triples: int64(r.Triples), Chunks: int64(r.Chunks),
		Skipped: int64(r.Skipped), Drift: r.Drift, Gone: r.Gone, Errors: r.Errors,
		StartedAt: stamp(r.StartedAt), EndedAt: stamp(r.EndedAt), DryRun: r.DryRun, Retracted: int64(r.Retracted),
	}
}

func (a athanorService) ProposeLivedbPlan(ctx context.Context, req *athanorv1.ProposeLivedbPlanRequest) (*athanorv1.LivedbPlan, error) {
	dsn := strings.TrimSpace(req.GetDsn())
	if dsn == "" {
		return nil, status.Error(codes.InvalidArgument, "dsn is required: a plan is proposed by reading the database's own schema")
	}
	if !a.s.livedbDialAllowed(dsn) {
		return nil, status.Error(codes.PermissionDenied, livedbRefusal)
	}
	var opts livedb.ProposeOptions
	if len(req.GetOptionsJson()) > 0 {
		if err := json.Unmarshal(req.GetOptionsJson(), &opts); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "options_json: %v", err)
		}
	}
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	key := callerKey(ctx)
	opts.By = key.ID // the proposer is the key, whatever the body said
	src := livedb.Source{Driver: strings.TrimSpace(req.GetDriver()), DSN: dsn, Schema: strings.TrimSpace(req.GetSchema()), Tables: req.GetTables()}
	plan, err := store.Propose(ctx, src, opts)
	if err != nil {
		return nil, livedbStatus(err, dsn)
	}
	return livedbPlanProto(plan)
}

func (a athanorService) AmendLivedbPlan(ctx context.Context, req *athanorv1.AmendLivedbPlanRequest) (*athanorv1.LivedbPlan, error) {
	id := ledgerTrim(req.GetId())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "a plan id is required")
	}
	var changes []livedb.Change
	if err := json.Unmarshal(req.GetChangesJson(), &changes); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "changes_json: %v", err)
	}
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	plan, err := store.Amend(ctx, id, changes, firstNonBlank(req.GetBy(), callerKey(ctx).ID))
	if err != nil {
		return nil, livedbStatus(err, "")
	}
	return livedbPlanProto(plan)
}

func (a athanorService) SignLivedbPlan(ctx context.Context, req *athanorv1.SignLivedbPlanRequest) (*athanorv1.LivedbPlan, error) {
	id, hash := ledgerTrim(req.GetId()), ledgerTrim(req.GetHash())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "a plan id is required")
	}
	if hash == "" {
		return nil, status.Error(codes.InvalidArgument, "hash is required: a signature names the plan the signer read")
	}
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	plan, err := store.Sign(ctx, id, hash, firstNonBlank(req.GetBy(), callerKey(ctx).ID), req.GetNote())
	if err != nil {
		return nil, livedbStatus(err, "")
	}
	return livedbPlanProto(plan)
}

func (a athanorService) GetLivedbPlan(ctx context.Context, req *athanorv1.GetLivedbPlanRequest) (*athanorv1.LivedbPlan, error) {
	id := ledgerTrim(req.GetId())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "a plan id is required")
	}
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	plan, err := store.Get(ctx, id)
	if err != nil {
		return nil, livedbStatus(err, "")
	}
	return livedbPlanProto(plan)
}

func (a athanorService) ListLivedbPlans(ctx context.Context, req *athanorv1.ListLivedbPlansRequest) (*athanorv1.ListLivedbPlansResponse, error) {
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	limit := int(req.GetLimit())
	if limit > livedbMaxLimit {
		limit = livedbMaxLimit
	}
	plans, err := store.List(ctx, livedb.ListQuery{SourceKey: ledgerTrim(req.GetSourceKey()), State: livedb.State(ledgerTrim(req.GetState())), Limit: max(limit, 0)})
	if err != nil {
		return nil, livedbStatus(err, "")
	}
	out := &athanorv1.ListLivedbPlansResponse{}
	for _, p := range plans {
		pp, err := livedbPlanProto(p)
		if err != nil {
			return nil, err
		}
		out.Plans = append(out.Plans, pp)
	}
	return out, nil
}

func (a athanorService) RunLivedbPlan(ctx context.Context, req *athanorv1.RunLivedbPlanRequest) (*athanorv1.LivedbRun, error) {
	plan, dsn := strings.TrimSpace(req.GetPlan()), strings.TrimSpace(req.GetDsn())
	if plan == "" {
		return nil, status.Error(codes.InvalidArgument, "plan is required: only a signed plan runs")
	}
	if dsn == "" {
		return nil, status.Error(codes.InvalidArgument, "dsn is required: the store never kept the credential, so a run supplies it again")
	}
	if !a.s.livedbDialAllowed(dsn) {
		return nil, status.Error(codes.PermissionDenied, livedbRefusal)
	}
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	key := callerKey(ctx)
	retrieval := req.GetRetrieval()
	report, err := store.Run(ctx, livedb.RunRequest{Plan: plan, DSN: dsn, DryRun: req.GetDryRun(), Retrieval: &retrieval, Namespace: strings.TrimSpace(req.GetNamespace())}, key.ID)
	if err != nil {
		return nil, livedbStatus(err, dsn)
	}
	a.s.emitLivedbDrift(report)
	return livedbRunProto(report), nil
}

func (a athanorService) ListLivedbRuns(ctx context.Context, req *athanorv1.ListLivedbRunsRequest) (*athanorv1.ListLivedbRunsResponse, error) {
	plan := ledgerTrim(req.GetPlan())
	if plan == "" {
		return nil, status.Error(codes.InvalidArgument, "plan is required: runs are read per plan")
	}
	store, err := a.livedbStore()
	if err != nil {
		return nil, err
	}
	limit := int(req.GetLimit())
	if limit > livedbMaxLimit {
		limit = livedbMaxLimit
	}
	reports, err := store.Runs(ctx, plan, max(limit, 0))
	if err != nil {
		return nil, livedbStatus(err, "")
	}
	out := &athanorv1.ListLivedbRunsResponse{}
	for _, r := range reports {
		out.Runs = append(out.Runs, livedbRunProto(r))
	}
	return out, nil
}

func livedbFollowProto(v livedbFollowView, note string) *athanorv1.LivedbFollow {
	out := &athanorv1.LivedbFollow{
		Id:        v.ID,
		Plan:      v.Plan,
		SourceKey: v.SourceKey,
		Redacted:  v.Redacted,
		Namespace: v.Namespace,
		State:     v.State,
		StartedAt: stamp(v.StartedAt),
		Error:     v.Error,
		Note:      note,
	}
	if v.StoppedAt != nil {
		out.StoppedAt = stamp(*v.StoppedAt)
	}
	if v.FirstPass != nil {
		out.FirstPass = livedbRunProto(*v.FirstPass)
	}
	return out
}

func (a athanorService) StartLivedbFollow(ctx context.Context, req *athanorv1.StartLivedbFollowRequest) (*athanorv1.LivedbFollow, error) {
	var mapping *importflow.MappingPlan
	if len(req.GetMappingJson()) > 0 {
		var m importflow.MappingPlan
		if err := json.Unmarshal(req.GetMappingJson(), &m); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "mapping_json: %v", err)
		}
		mapping = &m
	}
	view, err := a.s.launchLivedbFollow(ctx, callerKey(ctx), livedbFollowRequest{
		Plan:      req.GetPlan(),
		DSN:       req.GetDsn(),
		Mapping:   mapping,
		Namespace: req.GetNamespace(),
	})
	if err != nil {
		return nil, err
	}
	return livedbFollowProto(view, livedbFollowNote), nil
}

func (a athanorService) ListLivedbFollows(_ context.Context, _ *athanorv1.ListLivedbFollowsRequest) (*athanorv1.ListLivedbFollowsResponse, error) {
	out := &athanorv1.ListLivedbFollowsResponse{}
	for _, v := range a.s.follows.list() {
		out.Follows = append(out.Follows, livedbFollowProto(v, ""))
	}
	return out, nil
}

func (a athanorService) StopLivedbFollow(ctx context.Context, req *athanorv1.StopLivedbFollowRequest) (*athanorv1.LivedbFollow, error) {
	view, err := a.s.haltLivedbFollow(ctx, callerKey(ctx), req.GetId())
	if err != nil {
		return nil, err
	}
	return livedbFollowProto(view, ""), nil
}
