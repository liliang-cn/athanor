package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/liliang-cn/alchemy/pkg/alchemy"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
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

func TestOntologyProposeAndApproveOverGRPC(t *testing.T) {
	h := newHarness(t, &fakeRunner{result: proposingResult()})
	jobID := uploadAndCreate(t, h)
	c := athanorv1.NewAthanorClient(h.conn)

	v, err := c.DraftOntology(asKey("op-secret"), &athanorv1.DraftOntologyRequest{Document: []byte(ontologyDoc), Note: "seed"})
	if err != nil {
		t.Fatalf("DraftOntology: %v", err)
	}

	// Read-only key cannot propose or approve.
	if _, err := c.ProposeOntology(asKey("ro-secret"), &athanorv1.ProposeOntologyRequest{Id: v.GetId(), Job: jobID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader proposed an ontology: %v", err)
	}
	if _, err := c.ApproveOntology(asKey("ro-secret"), &athanorv1.ApproveOntologyRequest{Id: v.GetId(), Accept: []string{"Cluster"}, By: "liliang"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader approved an ontology: %v", err)
	}

	// Missing job is InvalidArgument; unknown job is NotFound.
	if _, err := c.ProposeOntology(asKey("op-secret"), &athanorv1.ProposeOntologyRequest{Id: v.GetId()}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("propose with no job answered %v, want InvalidArgument", err)
	}
	if _, err := c.ProposeOntology(asKey("op-secret"), &athanorv1.ProposeOntologyRequest{Id: v.GetId(), Job: "no-such-job"}); status.Code(err) != codes.NotFound {
		t.Fatalf("propose with unknown job answered %v, want NotFound", err)
	}

	proposed, err := c.ProposeOntology(asKey("op-secret"), &athanorv1.ProposeOntologyRequest{
		Id: v.GetId(), Job: jobID, Part: "prose", Note: "observed in runbook",
	})
	if err != nil {
		t.Fatalf("ProposeOntology: %v", err)
	}
	if proposed.GetState() != "proposed" || proposed.GetProposedFrom() != jobID || len(proposed.GetProposals()) != 2 {
		t.Fatalf("proposed = %+v", proposed)
	}

	// Unsigned approval is refused with InvalidArgument.
	if _, err := c.ApproveOntology(asKey("op-secret"), &athanorv1.ApproveOntologyRequest{
		Id: v.GetId(), Accept: []string{"Cluster", "member_of"},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unsigned ApproveOntology answered %v, want InvalidArgument", err)
	}

	approved, err := c.ApproveOntology(asKey("op-secret"), &athanorv1.ApproveOntologyRequest{
		Id: v.GetId(), Accept: []string{"Cluster", "member_of"}, By: "liliang", Note: "both are real",
	})
	if err != nil {
		t.Fatalf("ApproveOntology: %v", err)
	}
	if approved.GetId() != "sds-demo@2" || approved.GetParent() != "sds-demo@1" || approved.GetState() != "approved" || approved.GetApprovedBy() != "liliang" {
		t.Fatalf("approved = %+v", approved)
	}
}

func TestRulesWorkflowOverGRPC(t *testing.T) {
	h := chained(t)
	c := athanorv1.NewAthanorClient(h.conn)

	// Read-only key cannot draft, publish, or apply, but may list.
	if _, err := c.DraftRule(asKey("ro-secret"), &athanorv1.DraftRuleRequest{Document: []byte(chainRule)}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader drafted a rule: %v", err)
	}
	if _, err := c.ListRules(asKey("ro-secret"), &athanorv1.ListRulesRequest{}); err != nil {
		t.Fatalf("a reader could not list rules: %v", err)
	}

	draft, err := c.DraftRule(asKey("op-secret"), &athanorv1.DraftRuleRequest{Document: []byte(chainRule), Note: "initial"})
	if err != nil {
		t.Fatalf("DraftRule: %v", err)
	}
	if draft.GetId() != "chain@1" || draft.GetState() != "draft" || draft.GetLineage() != "chain" {
		t.Fatalf("draft = %+v", draft)
	}

	// Real apply on a draft is FailedPrecondition; dry run succeeds without writing.
	if _, err := c.ApplyRule(asKey("op-secret"), &athanorv1.ApplyRuleRequest{Id: "chain@1", By: "liliang"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("applying draft for real answered %v, want FailedPrecondition", err)
	}
	dry, err := c.ApplyRule(asKey("op-secret"), &athanorv1.ApplyRuleRequest{Id: "chain@1", By: "liliang", DryRun: true})
	if err != nil {
		t.Fatalf("dry-run ApplyRule: %v", err)
	}
	if !dry.GetDryRun() || len(dry.GetCreated()) != 1 {
		t.Fatalf("dry run = %+v", dry)
	}

	if _, err := c.PublishRule(asKey("ro-secret"), &athanorv1.PublishRuleRequest{Id: "chain@1"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader published a rule: %v", err)
	}
	pub, err := c.PublishRule(asKey("op-secret"), &athanorv1.PublishRuleRequest{Id: "chain@1", By: "liliang", Note: "approved"})
	if err != nil {
		t.Fatalf("PublishRule: %v", err)
	}
	if pub.GetRule().GetState() != "published" || pub.GetBy() != "liliang" {
		t.Fatalf("publish = %+v", pub)
	}

	listed, err := c.ListRules(asKey("ro-secret"), &athanorv1.ListRulesRequest{Lineage: "chain", State: "published"})
	if err != nil || len(listed.GetRules()) != 1 || listed.GetRules()[0].GetId() != "chain@1" {
		t.Fatalf("ListRules = %+v (%v)", listed, err)
	}

	// Unsigned apply is InvalidArgument; reader is PermissionDenied.
	if _, err := c.ApplyRule(asKey("ro-secret"), &athanorv1.ApplyRuleRequest{Id: "chain@1", By: "liliang"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader applied a rule: %v", err)
	}
	if _, err := c.ApplyRule(asKey("op-secret"), &athanorv1.ApplyRuleRequest{Id: "chain@1"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unsigned ApplyRule answered %v, want InvalidArgument", err)
	}

	firing, err := c.ApplyRule(asKey("op-secret"), &athanorv1.ApplyRuleRequest{Id: "chain@1", By: "liliang", Note: "derive chain"})
	if err != nil {
		t.Fatalf("ApplyRule: %v", err)
	}
	if firing.GetRule() != "chain@1" || len(firing.GetCreated()) != 1 || len(firing.GetEdges()) != 1 || firing.GetDryRun() {
		t.Fatalf("firing = %+v", firing)
	}
}

func TestSnapshotsWorkflowOverGRPC(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "keys.json")
	confinedKeys := `{"keys":[
		{"id":"operator","secret":"op-secret","clearance":"read-write"},
		{"id":"reader","secret":"ro-secret","clearance":"read-only"},
		{"id":"alice","secret":"alice-secret","clearance":"read-write","scope":{"user_id":"alice"}}
	]}`
	if err := os.WriteFile(keyFile, []byte(confinedKeys), 0o600); err != nil {
		t.Fatalf("keys: %v", err)
	}
	h := newHarnessWith(t, &fakeRunner{result: cannedResult()}, keyFile, dir)
	jobID := uploadAndCreate(t, h)
	c := athanorv1.NewAthanorClient(h.conn)

	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID, Load: "march"}); err != nil {
		t.Fatalf("Load: %v", err)
	}

	// Reader cannot take a snapshot, unsigned take is InvalidArgument.
	if _, err := c.TakeSnapshot(asKey("ro-secret"), &athanorv1.TakeSnapshotRequest{Name: "t1", By: "liliang"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("a reader took a snapshot: %v", err)
	}
	if _, err := c.TakeSnapshot(asKey("op-secret"), &athanorv1.TakeSnapshotRequest{Name: "t1"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unsigned TakeSnapshot answered %v, want InvalidArgument", err)
	}

	s1, err := c.TakeSnapshot(asKey("op-secret"), &athanorv1.TakeSnapshotRequest{Name: "before", By: "liliang", Note: "baseline"})
	if err != nil {
		t.Fatalf("TakeSnapshot before: %v", err)
	}
	if s1.GetName() != "before" || s1.GetState() != "kept" || s1.GetDecision() == "" || len(s1.GetGradesJson()) == 0 {
		t.Fatalf("s1 = %+v", s1)
	}

	time.Sleep(5 * time.Millisecond)
	factID := aLoadedFact(t, h)
	regrade(t, h, factID, cortexdb.GradeHeld)

	s2, err := c.TakeSnapshot(asKey("op-secret"), &athanorv1.TakeSnapshotRequest{Name: "after", By: "liliang", Note: "after regrade"})
	if err != nil {
		t.Fatalf("TakeSnapshot after: %v", err)
	}
	if s2.GetName() != "after" || s2.GetDecision() == "" {
		t.Fatalf("s2 = %+v", s2)
	}

	list, err := c.ListSnapshots(asKey("ro-secret"), &athanorv1.ListSnapshotsRequest{})
	if err != nil || list.GetCount() != 2 || len(list.GetSnapshots()) != 2 {
		t.Fatalf("ListSnapshots = %+v (%v)", list, err)
	}

	diff, err := c.DiffSnapshots(asKey("ro-secret"), &athanorv1.DiffSnapshotsRequest{From: "before", To: "after"})
	if err != nil {
		t.Fatalf("DiffSnapshots: %v", err)
	}
	if diff.GetFrom().GetName() != "before" || diff.GetTo().GetName() != "after" || diff.GetCounts().GetRegraded() < 1 || diff.GetCounts().GetFell() < 1 {
		t.Fatalf("DiffSnapshots = %+v", diff)
	}

	// Row confinement: alice sees zero of operator's snapshots and cannot diff them.
	aliceList, err := c.ListSnapshots(asKey("alice-secret"), &athanorv1.ListSnapshotsRequest{})
	if err != nil || aliceList.GetCount() != 0 {
		t.Fatalf("confined ListSnapshots = %+v (%v)", aliceList, err)
	}
	if _, err := c.DiffSnapshots(asKey("alice-secret"), &athanorv1.DiffSnapshotsRequest{From: "before", To: "after"}); status.Code(err) != codes.NotFound {
		t.Fatalf("confined DiffSnapshots answered %v, want NotFound", err)
	}
}
