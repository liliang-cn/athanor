package server

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/liliang-cn/alchemy/pkg/alchemy"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
)

// The gRPC door is the REST door's acts under another spelling: the same
// policy, the same refusals, the same ledger.

func TestALoadOverGRPCLandsListsAndDrops(t *testing.T) {
	h := newHarness(t, &fakeRunner{result: cannedResult()})
	jobID := uploadAndCreate(t, h)
	c := athanorv1.NewAthanorClient(h.conn)

	out, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID, Load: "runbook"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if out.GetBy() != "operator" || out.GetLoad() != "runbook" || out.GetReport().GetEntities() != 2 || out.GetReport().GetRelations() != 1 {
		t.Fatalf("Load answered %+v", out)
	}
	if out.GetDecision() == "" {
		t.Fatalf("a load over gRPC left no ledger entry: %+v", out)
	}
	tally, err := h.srv.db.ContractTally(context.Background())
	if err != nil {
		t.Fatalf("tally: %v", err)
	}
	if got := tally.Asserted.Nodes + tally.Asserted.Edges; got != 3 {
		t.Fatalf("asserted records = %d, want 3", got)
	}

	// The same job under the same name again converges; a second name is a
	// second load. Neither is refused.
	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID, Load: "runbook"}); err != nil {
		t.Fatalf("reload: %v", err)
	}

	list, err := c.ListLoads(asKey("ro-secret"), &athanorv1.ListLoadsRequest{})
	if err != nil {
		t.Fatalf("ListLoads: %v", err)
	}
	if len(list.GetLoads()) != 1 || list.GetLoads()[0].GetName() != "runbook" || list.GetLoads()[0].GetFinished() == "" {
		t.Fatalf("ListLoads = %+v", list.GetLoads())
	}

	if _, err := c.DropLoad(asKey("op-secret"), &athanorv1.DropLoadRequest{Load: "runbook", By: "liliang"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a drop with no reason answered %v, want InvalidArgument", err)
	}
	drop, err := c.DropLoad(asKey("op-secret"), &athanorv1.DropLoadRequest{Load: "runbook", By: "liliang", Why: "test"})
	if err != nil {
		t.Fatalf("DropLoad: %v", err)
	}
	if drop.GetDecision() == "" {
		t.Fatalf("a drop left no ledger entry: %+v", drop)
	}
	if _, err := c.DropLoad(asKey("op-secret"), &athanorv1.DropLoadRequest{Load: "runbook", By: "liliang", Why: "again"}); status.Code(err) != codes.NotFound {
		t.Fatalf("dropping a load that is gone answered %v, want NotFound", err)
	}
}

func TestTheGRPCDoorKeepsThePolicy(t *testing.T) {
	h := newHarness(t, &fakeRunner{result: cannedResult()})
	jobID := uploadAndCreate(t, h)
	c := athanorv1.NewAthanorClient(h.conn)

	if _, err := c.Load(asKey("ro-secret"), &athanorv1.LoadRequest{Job: jobID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader loaded over gRPC: %v", err)
	}
	if _, err := c.Load(context.Background(), &athanorv1.LoadRequest{Job: jobID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("no key loaded over gRPC: %v", err)
	}
	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: "no-such-job"}); status.Code(err) != codes.NotFound {
		t.Fatalf("an unknown job answered %v, want NotFound", err)
	}
	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID, Load: "a/b"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a load name no URL can address answered %v, want InvalidArgument", err)
	}
	if _, err := c.ListLoads(asKey("ro-secret"), &athanorv1.ListLoadsRequest{}); err != nil {
		t.Fatalf("a reader could not list: %v", err)
	}
}

func TestAHeldJobIsAFailedPreconditionOverGRPC(t *testing.T) {
	held := cannedResult()
	held.Conflicts = []alchemy.Conflict{{
		Kind: alchemy.ConflictCardinality, Subject: "drbdresource:sds-meta",
		Detail: "two nodes claim to promote it",
	}}
	h := newHarness(t, &fakeRunner{result: held})
	jobID := uploadAndCreate(t, h)
	c := athanorv1.NewAthanorClient(h.conn)
	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a held job answered %v, want FailedPrecondition", err)
	}
}

func TestAVocabularyIsDraftedPublishedAndCurrentOverGRPC(t *testing.T) {
	h := newHarness(t, &fakeRunner{result: cannedResult()})
	c := athanorv1.NewAthanorClient(h.conn)

	if _, err := c.CurrentOntology(asKey("ro-secret"), &athanorv1.CurrentOntologyRequest{Lineage: "sds-demo"}); status.Code(err) != codes.NotFound {
		t.Fatalf("an unpublished lineage answered %v, want NotFound", err)
	}
	if _, err := c.DraftOntology(asKey("ro-secret"), &athanorv1.DraftOntologyRequest{Document: []byte(testOntology)}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader drafted a vocabulary: %v", err)
	}
	v, err := c.DraftOntology(asKey("op-secret"), &athanorv1.DraftOntologyRequest{Document: []byte(testOntology), Note: "first"})
	if err != nil {
		t.Fatalf("DraftOntology: %v", err)
	}
	if v.GetState() != "draft" || v.GetLineage() == "" {
		t.Fatalf("draft = %+v", v)
	}
	if _, err := c.DraftOntology(asKey("op-secret"), &athanorv1.DraftOntologyRequest{Document: []byte(testOntology)}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("drafting the same id twice answered %v, want AlreadyExists", err)
	}
	pub, err := c.PublishOntology(asKey("op-secret"), &athanorv1.PublishOntologyRequest{Id: v.GetId()})
	if err != nil {
		t.Fatalf("PublishOntology: %v", err)
	}
	if pub.GetBy() != "operator" || pub.GetVersion().GetState() != "published" {
		t.Fatalf("publish = %+v", pub)
	}
	cur, err := c.CurrentOntology(asKey("ro-secret"), &athanorv1.CurrentOntologyRequest{Lineage: v.GetLineage()})
	if err != nil {
		t.Fatalf("CurrentOntology: %v", err)
	}
	if cur.GetId() != v.GetId() || string(cur.GetDocument()) == "" {
		t.Fatalf("current = %+v", cur)
	}
	list, err := c.ListOntologies(asKey("ro-secret"), &athanorv1.ListOntologiesRequest{Lineage: v.GetLineage()})
	if err != nil || len(list.GetVersions()) != 1 {
		t.Fatalf("ListOntologies = %+v, %v", list, err)
	}
}
