package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	alchemycdb "github.com/liliang-cn/alchemy/connectors/cortexdb"
	"github.com/liliang-cn/alchemy/pkg/sink"
	"github.com/liliang-cn/athanor/pkg/ontologies"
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

	athanorv1.Athanor_ProposeLivedbPlan_FullMethodName: {livedbOperation, authz.Write},
	athanorv1.Athanor_AmendLivedbPlan_FullMethodName:   {livedbOperation, authz.Write},
	athanorv1.Athanor_SignLivedbPlan_FullMethodName:    {livedbOperation, authz.Write},
	athanorv1.Athanor_GetLivedbPlan_FullMethodName:     {livedbOperation, authz.Read},
	athanorv1.Athanor_ListLivedbPlans_FullMethodName:   {livedbOperation, authz.Read},
	athanorv1.Athanor_RunLivedbPlan_FullMethodName:     {livedbOperation, authz.Write},
	athanorv1.Athanor_ListLivedbRuns_FullMethodName:    {livedbOperation, authz.Read},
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
	return &athanorv1.OntologyVersion{
		Id: v.ID, Lineage: v.Lineage, State: string(v.State), Parent: v.Parent,
		Document: []byte(v.Document), CreatedBy: v.CreatedBy, CreatedAt: stamp(v.CreatedAt),
	}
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
