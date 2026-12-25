package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	alchemycdb "github.com/liliang-cn/alchemy/connectors/cortexdb"
	"github.com/liliang-cn/alchemy/pkg/sink"
	"github.com/liliang-cn/alchemy/pkg/wire"
	alchemyv1 "github.com/liliang-cn/alchemy/proto/alchemy/v1"
	"github.com/liliang-cn/athanor/pkg/ontologies"
	"github.com/liliang-cn/athanor/pkg/rules"
	"github.com/liliang-cn/athanor/pkg/snapshots"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
	"github.com/liliang-cn/cortexdb/v2/pkg/authz"
)

// athanor.v1 over gRPC: the same acts as the REST routes under /athanor/, for
// a program that already speaks alchemy.v1 and cortexdb.v1 on this port. The
// handlers are thin on purpose: authorization is the interceptor's
// (authorizeAthanor), and each act is the function its REST route calls.

const athanorPrefix = "/athanor.v1.Athanor/"

// athanorAccess is each method's operation in the key policy and whether it
// reads or writes: the same operations the REST routes authorize against, so a
// key scoped for one door is scoped for both.
var athanorAccess = map[string]struct {
	operation string
	access    authz.Access
}{
	athanorv1.Athanor_Load_FullMethodName:            {"athanor.loads", authz.Write},
	athanorv1.Athanor_ListLoads_FullMethodName:       {"athanor.loads", authz.Read},
	athanorv1.Athanor_DropLoad_FullMethodName:        {"athanor.loads", authz.Write},
	athanorv1.Athanor_DraftOntology_FullMethodName:   {ontologyOperation, authz.Write},
	athanorv1.Athanor_GetOntology_FullMethodName:     {ontologyOperation, authz.Read},
	athanorv1.Athanor_CurrentOntology_FullMethodName: {ontologyOperation, authz.Read},
	athanorv1.Athanor_ListOntologies_FullMethodName:  {ontologyOperation, authz.Read},
	athanorv1.Athanor_PublishOntology_FullMethodName: {ontologyOperation, authz.Write},
	athanorv1.Athanor_ProposeOntology_FullMethodName: {ontologyOperation, authz.Write},
	athanorv1.Athanor_ApproveOntology_FullMethodName: {ontologyOperation, authz.Write},

	athanorv1.Athanor_ProposeLivedbPlan_FullMethodName: {livedbOperation, authz.Write},
	athanorv1.Athanor_AmendLivedbPlan_FullMethodName:   {livedbOperation, authz.Write},
	athanorv1.Athanor_SignLivedbPlan_FullMethodName:    {livedbOperation, authz.Write},
	athanorv1.Athanor_GetLivedbPlan_FullMethodName:     {livedbOperation, authz.Read},
	athanorv1.Athanor_ListLivedbPlans_FullMethodName:   {livedbOperation, authz.Read},
	athanorv1.Athanor_RunLivedbPlan_FullMethodName:     {livedbOperation, authz.Write},
	athanorv1.Athanor_ListLivedbRuns_FullMethodName:    {livedbOperation, authz.Read},
	athanorv1.Athanor_StartLivedbFollow_FullMethodName: {livedbOperation, authz.Write},
	athanorv1.Athanor_ListLivedbFollows_FullMethodName: {livedbOperation, authz.Read},
	athanorv1.Athanor_StopLivedbFollow_FullMethodName:  {livedbOperation, authz.Write},

	athanorv1.Athanor_DraftRule_FullMethodName:   {ruleOperation, authz.Write},
	athanorv1.Athanor_PublishRule_FullMethodName: {ruleOperation, authz.Write},
	athanorv1.Athanor_ListRules_FullMethodName:   {ruleOperation, authz.Read},
	athanorv1.Athanor_ApplyRule_FullMethodName:   {ruleOperation, authz.Write},

	athanorv1.Athanor_TakeSnapshot_FullMethodName:  {snapshotOperation, authz.Write},
	athanorv1.Athanor_ListSnapshots_FullMethodName: {snapshotOperation, authz.Read},
	athanorv1.Athanor_DiffSnapshots_FullMethodName: {snapshotOperation, authz.Read},

	athanorv1.Athanor_BrainHealth_FullMethodName: {healthOperation, authz.Read},
}

func (s *Server) authorizeAthanor(ctx context.Context, fullMethod string) (authz.Key, error) {
	m, classified := athanorAccess[fullMethod]
	if !classified {
		return authz.Key{}, status.Errorf(codes.PermissionDenied, "denied: %s is not classified as a read or a write", fullMethod)
	}
	if !s.keys.Enabled() {
		return authz.Key{ID: openKeyID, Clearance: authz.ReadWrite}, nil
	}
	secret, ok := bearerFrom(ctx)
	if !ok {
		return authz.Key{}, status.Error(codes.Unauthenticated, "missing authorization metadata")
	}
	key, ok := s.keys.Lookup(secret)
	if !ok {
		return authz.Key{}, status.Error(codes.Unauthenticated, "invalid token")
	}
	if err := key.AuthorizeOperation(m.operation, authz.Method{Access: m.access}); err != nil {
		return authz.Key{}, status.Error(codes.PermissionDenied, err.Error())
	}
	return key, nil
}

// statusHTTP is the REST door's reading of a status an act returned.
func statusHTTP(err error) int {
	switch status.Code(err) {
	case codes.InvalidArgument:
		return http.StatusBadRequest
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.NotFound:
		return http.StatusNotFound
	case codes.AlreadyExists, codes.FailedPrecondition:
		return http.StatusConflict
	case codes.Unavailable:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// ontologyStatus is ontologyError's mapping, as a status.
func ontologyStatus(err error) error {
	switch {
	case errors.Is(err, ontologies.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ontologies.ErrExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, ontologies.ErrState):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, ontologies.ErrUnsigned), errors.Is(err, ontologies.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

type athanorService struct {
	athanorv1.UnimplementedAthanorServer
	s *Server
}

func (a athanorService) Load(ctx context.Context, req *athanorv1.LoadRequest) (*athanorv1.LoadResponse, error) {
	out, err := a.s.load(ctx, callerKey(ctx), loadRequest{
		Job: req.GetJob(), Load: strings.TrimSpace(req.GetLoad()), Collection: req.GetCollection(), Replace: req.GetReplace(),
	})
	if err != nil {
		return nil, err
	}
	return &athanorv1.LoadResponse{
		Job: out.Job, Load: out.Load, By: out.By, Report: loadReportProto(out.Report),
		Decision: out.Decision, LedgerError: out.LedgerError,
		Derived: int64(derivedCount(out.Fired)), RulesError: refireErrors(out.Fired),
	}, nil
}

func loadReportProto(r sink.Report) *athanorv1.LoadReport {
	out := &athanorv1.LoadReport{
		Digest: r.Digest, Converged: r.Converged,
		Entities: int64(r.Entities), Corroborated: int64(r.Corroborated), Relations: int64(r.Relations),
		Chunks: int64(r.Chunks), Vectors: int64(r.Vectors), Violations: int64(r.Violations),
		Duplicates: int64(r.Duplicates), Guesses: int64(r.Guesses), Unread: int64(r.Unread),
		Supersessions: int64(r.Supersessions), Batches: int64(r.Batches),
	}
	for _, l := range r.Lost {
		out.Lost = append(out.Lost, &athanorv1.Loss{What: l.What, Count: int64(l.Count), Why: l.Why})
	}
	return out
}

func (a athanorService) ListLoads(ctx context.Context, _ *athanorv1.ListLoadsRequest) (*athanorv1.ListLoadsResponse, error) {
	runs, err := alchemycdb.New(a.s.db, alchemycdb.Options{}).Runs(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list loads: %v", err)
	}
	out := &athanorv1.ListLoadsResponse{}
	for _, r := range runs {
		e := &athanorv1.LoadEntry{
			Name: r.ID, Digest: r.Digest, Started: stamp(r.Started), Finished: stamp(r.Finished),
			Counts: &athanorv1.LoadCounts{
				Entities: int64(r.Counts.Entities), Relations: int64(r.Counts.Relations), Chunks: int64(r.Counts.Chunks),
				Violations: int64(r.Counts.Violations), Unread: int64(r.Counts.ChunksUnread),
			},
		}
		out.Loads = append(out.Loads, e)
	}
	return out, nil
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (a athanorService) DropLoad(ctx context.Context, req *athanorv1.DropLoadRequest) (*athanorv1.DropLoadResponse, error) {
	key := callerKey(ctx)
	name := strings.TrimSpace(req.GetLoad())
	out, err := a.s.drop(ctx, key, name, loadDropRequest{By: req.GetBy(), Why: req.GetWhy()})
	if err != nil {
		return nil, err
	}
	return &athanorv1.DropLoadResponse{Load: name, Digest: out.Report.Digest, Decision: out.Decision, LedgerError: out.LedgerError}, nil
}

func versionProto(v ontologies.Version) *athanorv1.OntologyVersion {
	out := &athanorv1.OntologyVersion{
		Id: v.ID, Lineage: v.Lineage, State: string(v.State), Parent: v.Parent,
		Document: []byte(v.Document), CreatedBy: v.CreatedBy, CreatedAt: stamp(v.CreatedAt),
		Part: v.Part, ProposedFrom: v.ProposedFrom, ApprovedBy: v.ApprovedBy, Note: v.Note,
	}
	if v.ApprovedAt != nil {
		out.ApprovedAt = stamp(*v.ApprovedAt)
	}
	for _, p := range v.Proposals {
		out.Proposals = append(out.Proposals, &athanorv1.OntologyProposal{
			Kind:    string(p.Kind),
			Type:    p.Type,
			Records: int64(p.Records),
			From:    p.From,
			To:      p.To,
			Sources: p.Sources,
		})
	}
	return out
}

func (a athanorService) DraftOntology(ctx context.Context, req *athanorv1.DraftOntologyRequest) (*athanorv1.OntologyVersion, error) {
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if bad := reservedAttributes(req.GetDocument()); len(bad) > 0 {
		return nil, status.Error(codes.InvalidArgument, reservedRefusal(bad))
	}
	v, err := store.Draft(ctx, req.GetDocument(), callerKey(ctx).ID, strings.TrimSpace(req.GetNote()))
	if err != nil {
		return nil, ontologyStatus(err)
	}
	return versionProto(v), nil
}

func (a athanorService) GetOntology(ctx context.Context, req *athanorv1.GetOntologyRequest) (*athanorv1.OntologyVersion, error) {
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	v, err := store.Get(ctx, strings.TrimSpace(req.GetId()))
	if err != nil {
		return nil, ontologyStatus(err)
	}
	return versionProto(v), nil
}

func (a athanorService) CurrentOntology(ctx context.Context, req *athanorv1.CurrentOntologyRequest) (*athanorv1.OntologyVersion, error) {
	lineage := strings.TrimSpace(req.GetLineage())
	if lineage == "" {
		return nil, status.Error(codes.InvalidArgument, "lineage is required: it is the half of an id before the @")
	}
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	v, err := store.Current(ctx, lineage)
	if err != nil {
		return nil, ontologyStatus(err)
	}
	return versionProto(v), nil
}

func (a athanorService) ListOntologies(ctx context.Context, req *athanorv1.ListOntologiesRequest) (*athanorv1.ListOntologiesResponse, error) {
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	vs, err := store.List(ctx, strings.TrimSpace(req.GetLineage()))
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	out := &athanorv1.ListOntologiesResponse{}
	for _, v := range vs {
		out.Versions = append(out.Versions, versionProto(v))
	}
	return out, nil
}

func (a athanorService) PublishOntology(ctx context.Context, req *athanorv1.PublishOntologyRequest) (*athanorv1.PublishOntologyResponse, error) {
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	key := callerKey(ctx)
	by := strings.TrimSpace(req.GetBy())
	if by == "" {
		by = key.ID
	}
	v, retired, err := store.Publish(ctx, strings.TrimSpace(req.GetId()), ontologies.Publication{By: by, Key: key.ID, Note: req.GetNote()})
	if err != nil {
		return nil, ontologyStatus(err)
	}
	return &athanorv1.PublishOntologyResponse{Version: versionProto(v), Retired: retired, By: by}, nil
}

func (a athanorService) ProposeOntology(ctx context.Context, req *athanorv1.ProposeOntologyRequest) (*athanorv1.OntologyVersion, error) {
	id := strings.TrimSpace(req.GetId())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "an ontology id is required")
	}
	jobID := strings.TrimSpace(req.GetJob())
	if jobID == "" {
		return nil, status.Error(codes.InvalidArgument, "job is required: a proposal is what one run under this vocabulary observed")
	}
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	res, err := a.s.alchemy.GetResult(withInternalToken(ctx, a.s.internal), &alchemyv1.GetResultRequest{JobId: jobID})
	if err != nil {
		if st, ok := status.FromError(err); ok && (st.Code() == codes.NotFound || st.Code() == codes.FailedPrecondition || st.Code() == codes.ResourceExhausted) {
			return nil, err
		}
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	result := wire.ResultFromProto(res)
	v, err := store.Propose(ctx, id, jobID, strings.TrimSpace(req.GetPart()), result.Proposals, callerKey(ctx).ID, req.GetNote())
	if err != nil {
		return nil, ontologyStatus(err)
	}
	return versionProto(v), nil
}

func (a athanorService) ApproveOntology(ctx context.Context, req *athanorv1.ApproveOntologyRequest) (*athanorv1.OntologyVersion, error) {
	id := strings.TrimSpace(req.GetId())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "an ontology id is required")
	}
	store, err := a.s.ontologies()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	v, err := store.Approve(ctx, id, ontologies.Approval{
		Accept: req.GetAccept(),
		By:     req.GetBy(),
		Key:    callerKey(ctx).ID,
		Note:   req.GetNote(),
		NewID:  req.GetNewId(),
		Part:   req.GetPart(),
	})
	if err != nil {
		return nil, ontologyStatus(err)
	}
	return versionProto(v), nil
}

func ruleStatus(err error) error {
	switch {
	case errors.Is(err, rules.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, rules.ErrExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, rules.ErrState), errors.Is(err, rules.ErrCapped):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, rules.ErrUnsigned), errors.Is(err, rules.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

func ruleVersionProto(r rules.Rule) *athanorv1.RuleVersion {
	out := &athanorv1.RuleVersion{
		Id:          r.ID,
		Lineage:     r.Lineage,
		State:       string(r.State),
		Parent:      r.Parent,
		Text:        r.Text,
		Name:        r.Name,
		Confidence:  r.Confidence,
		Weight:      r.Weight,
		Metadata:    r.Metadata,
		Note:        r.Note,
		CreatedBy:   r.CreatedBy,
		CreatedAt:   stamp(r.CreatedAt),
		PublishedBy: r.PublishedBy,
	}
	if r.PublishedAt != nil {
		out.PublishedAt = stamp(*r.PublishedAt)
	}
	if r.RetiredAt != nil {
		out.RetiredAt = stamp(*r.RetiredAt)
	}
	return out
}

func ruleFiringProto(f rules.Firing) *athanorv1.RuleFiring {
	out := &athanorv1.RuleFiring{
		Act:         f.Act,
		Rule:        f.Rule,
		Lineage:     f.Lineage,
		By:          f.By,
		Actor:       f.Actor,
		At:          stamp(f.At),
		Note:        f.Note,
		DryRun:      f.DryRun,
		Document:    f.Document,
		Iterations:  int32(f.Iterations),
		Candidates:  int32(f.Candidates),
		Created:     f.Created,
		Unchanged:   f.Unchanged,
		Deleted:     f.Deleted,
		Unresolved:  f.Unresolved,
		LedgerError: f.LedgerError,
	}
	for _, e := range f.Edges {
		out.Edges = append(out.Edges, &athanorv1.DerivedEdge{
			EdgeId:     e.EdgeID,
			From:       e.From,
			To:         e.To,
			Type:       e.Type,
			Confidence: e.Confidence,
			Supports:   e.Supports,
		})
	}
	return out
}

func (a athanorService) DraftRule(ctx context.Context, req *athanorv1.DraftRuleRequest) (*athanorv1.RuleVersion, error) {
	store, err := a.s.rules()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	declared, err := store.Draft(ctx, req.GetDocument(), callerKey(ctx).ID, strings.TrimSpace(req.GetNote()))
	if err != nil {
		return nil, ruleStatus(err)
	}
	return ruleVersionProto(declared), nil
}

func (a athanorService) PublishRule(ctx context.Context, req *athanorv1.PublishRuleRequest) (*athanorv1.PublishRuleResponse, error) {
	id := strings.TrimSpace(req.GetId())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "a rule id is required")
	}
	store, err := a.s.rules()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	key := callerKey(ctx)
	by := strings.TrimSpace(req.GetBy())
	if by == "" {
		by = key.ID
	}
	published, retired, err := store.Publish(ctx, id, rules.Signature{By: by, Key: key.ID, Note: req.GetNote()})
	if err != nil {
		return nil, ruleStatus(err)
	}
	return &athanorv1.PublishRuleResponse{Rule: ruleVersionProto(published), Retired: retired, By: by}, nil
}

func (a athanorService) ListRules(ctx context.Context, req *athanorv1.ListRulesRequest) (*athanorv1.ListRulesResponse, error) {
	store, err := a.s.rules()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	declared, err := store.List(ctx, strings.TrimSpace(req.GetLineage()), rules.State(strings.TrimSpace(req.GetState())))
	if err != nil {
		return nil, ruleStatus(err)
	}
	out := &athanorv1.ListRulesResponse{}
	for _, r := range declared {
		out.Rules = append(out.Rules, ruleVersionProto(r))
	}
	return out, nil
}

func (a athanorService) ApplyRule(ctx context.Context, req *athanorv1.ApplyRuleRequest) (*athanorv1.RuleFiring, error) {
	id := strings.TrimSpace(req.GetId())
	if id == "" {
		return nil, status.Error(codes.InvalidArgument, "a rule id is required")
	}
	store, err := a.s.rules()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	firing, err := store.Apply(ctx, id, rules.Application{
		By:             req.GetBy(),
		Key:            callerKey(ctx).ID,
		Note:           req.GetNote(),
		Document:       req.GetDocument(),
		DryRun:         req.GetDryRun(),
		DeleteExisting: req.GetDeleteExisting(),
		MaxIterations:  int(req.GetMaxIterations()),
		MaxDerived:     int(req.GetMaxDerived()),
	})
	if err != nil {
		return nil, ruleStatus(err)
	}
	if firing.LedgerError != "" {
		log.Printf("athanor: ledger: firing %s of rule %s: %s", firing.Act, id, firing.LedgerError)
	}
	return ruleFiringProto(firing), nil
}

func snapshotStatus(err error) error {
	switch {
	case errors.Is(err, snapshots.ErrNotFound):
		return status.Error(codes.NotFound, notFoundSnapshot)
	case errors.Is(err, snapshots.ErrExists):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, snapshots.ErrUnsigned), errors.Is(err, snapshots.ErrInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

func snapshotProto(snap snapshots.Snapshot) (*athanorv1.Snapshot, error) {
	grades, err := json.Marshal(snap.Grades)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "marshal grades: %v", err)
	}
	out := &athanorv1.Snapshot{
		Name:  snap.Name,
		At:    stamp(snap.At),
		State: string(snap.State),
		Actor: snap.Actor,
		By:    snap.By,
		Note:  snap.Note,
		Counts: &athanorv1.SnapshotCounts{
			Nodes:   int64(snap.Counts.Nodes),
			Edges:   int64(snap.Counts.Edges),
			Orphans: int64(snap.Counts.Orphans),
		},
		GradesJson: grades,
		Footing: &athanorv1.SnapshotFooting{
			Ontologies: snap.Footing.Ontologies,
			Loads:      snap.Footing.Loads,
			MoreLoads:  snap.Footing.MoreLoads,
			LoadCount:  int64(snap.Footing.LoadCount),
		},
		DroppedActor: snap.DroppedActor,
		DroppedBy:    snap.DroppedBy,
		DropNote:     snap.DropNote,
	}
	if snap.Replaced != nil {
		out.Replaced = stamp(*snap.Replaced)
	}
	if snap.DroppedAt != nil {
		out.DroppedAt = stamp(*snap.DroppedAt)
	}
	return out, nil
}

func snapshotProtoLimit(raw int32) int {
	if raw <= 0 {
		return snapshotDefaultLimit
	}
	if int(raw) > snapshotMaxLimit {
		return snapshotMaxLimit
	}
	return int(raw)
}

func (a athanorService) TakeSnapshot(ctx context.Context, req *athanorv1.TakeSnapshotRequest) (*athanorv1.Snapshot, error) {
	store, err := a.s.snapshots()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	snap, err := store.Take(ctx, snapshots.Taking{
		Name:    req.GetName(),
		By:      req.GetBy(),
		Actor:   callerKey(ctx).ID,
		Note:    req.GetNote(),
		Replace: req.GetReplace(),
		Footing: a.s.footing(ctx),
	})
	if err != nil {
		return nil, snapshotStatus(err)
	}
	out, err := snapshotProto(snap)
	if err != nil {
		return nil, err
	}
	if decision, err := a.s.recordSnapshot(ctx, snap, snapshotTake); err != nil {
		log.Printf("athanor: ledger: snapshot %s: %v", snap.Name, err)
		out.LedgerError = err.Error()
	} else {
		out.Decision = decision
	}
	return out, nil
}

func (a athanorService) ListSnapshots(ctx context.Context, req *athanorv1.ListSnapshotsRequest) (*athanorv1.ListSnapshotsResponse, error) {
	store, err := a.s.snapshots()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	q := snapshots.ListQuery{
		State: snapshots.State(ledgerTrim(req.GetState())),
		Limit: snapshotProtoLimit(req.GetLimit()),
	}
	actor, confined := ledgerConfinement(callerKey(ctx))
	if confined {
		if actor == "" {
			return &athanorv1.ListSnapshotsResponse{}, nil
		}
		q.Actor = actor
	}
	list, err := store.List(ctx, q)
	if err != nil {
		return nil, snapshotStatus(err)
	}
	out := &athanorv1.ListSnapshotsResponse{Count: int64(len(list))}
	for _, snap := range list {
		p, err := snapshotProto(snap)
		if err != nil {
			return nil, err
		}
		out.Snapshots = append(out.Snapshots, p)
	}
	return out, nil
}

func (a athanorService) DiffSnapshots(ctx context.Context, req *athanorv1.DiffSnapshotsRequest) (*athanorv1.SnapshotDiff, error) {
	from, to := ledgerTrim(req.GetFrom()), ledgerTrim(req.GetTo())
	if from == "" || to == "" {
		return nil, status.Error(codes.InvalidArgument, "from and to are both required: they are the names of two moments")
	}
	store, err := a.s.snapshots()
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	key := callerKey(ctx)
	for _, name := range []string{from, to} {
		snap, err := store.Get(ctx, name)
		if err != nil {
			return nil, snapshotStatus(err)
		}
		if !maySee(key, snap) {
			return nil, status.Error(codes.NotFound, notFoundSnapshot)
		}
	}
	diff, err := store.Diff(ctx, from, to, snapshots.DiffOptions{
		Limit:     snapshotProtoLimit(req.GetLimit()),
		Cursor:    ledgerTrim(req.GetCursor()),
		NodeTypes: req.GetNodeTypes(),
		EdgeTypes: req.GetEdgeTypes(),
	})
	if err != nil {
		return nil, snapshotStatus(err)
	}
	fromProto, err := snapshotProto(diff.From)
	if err != nil {
		return nil, err
	}
	toProto, err := snapshotProto(diff.To)
	if err != nil {
		return nil, err
	}
	out := &athanorv1.SnapshotDiff{
		From: fromProto,
		To:   toProto,
		Counts: &athanorv1.SnapshotDiffCounts{
			Added:     int64(diff.Counts.Added),
			Withdrawn: int64(diff.Counts.Withdrawn),
			Regraded:  int64(diff.Counts.Regraded),
			Changed:   int64(diff.Counts.Changed),
			Fell:      int64(diff.Counts.Fell),
		},
		NextCursor: diff.NextCursor,
		Truncated:  diff.Truncated,
	}
	for _, c := range diff.Changes {
		out.Changes = append(out.Changes, &athanorv1.SnapshotChange{
			Id:       c.ID,
			Kind:     string(c.Kind),
			Edge:     c.Edge,
			Type:     c.Type,
			Label:    c.Label,
			From:     c.From,
			To:       c.To,
			WasGrade: c.WasGrade,
			NowGrade: c.NowGrade,
			Fell:     c.Fell,
		})
	}
	return out, nil
}
