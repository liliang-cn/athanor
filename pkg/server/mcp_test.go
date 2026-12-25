package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/liliang-cn/alchemy/pkg/alchemy"
	athanorv1 "github.com/liliang-cn/athanor/proto/athanor/v1"
	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

type bearerTransport struct {
	base  http.RoundTripper
	token string
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	if b.token != "" {
		clone.Header.Set("Authorization", "Bearer "+b.token)
	}
	rt := b.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(clone)
}

func connectMCPClient(t *testing.T, httpAddr, token string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "athanor-test-client", Version: "1.0.0"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             "http://" + httpAddr + "/mcp",
		HTTPClient:           &http.Client{Transport: bearerTransport{token: token}},
		DisableStandaloneSSE: true,
	}
	sess, err := client.Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess
}

func callMCPJSON(t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	if res.IsError {
		t.Fatalf("CallTool(%s) returned tool error: %+v", name, res.Content)
	}
	if len(res.Content) == 0 {
		t.Fatalf("CallTool(%s) returned empty content", name)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("CallTool(%s) content[0] is %T, want *mcp.TextContent", name, res.Content[0])
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(tc.Text), &out); err != nil {
		t.Fatalf("unmarshal CallTool(%s) JSON: %v (%s)", name, err, tc.Text)
	}
	return out
}

func TestMCPAuthAndToolsOverStreamableHTTP(t *testing.T) {
	h := newHarness(t, &fakeRunner{
		result: alchemy.Result{
			Entities: []alchemy.Entity{
				{ID: "e1", Type: "Company", Name: "Acme Corp"},
				{ID: "e2", Type: "Product", Name: "Anvil"},
			},
			Relations: []alchemy.Relation{
				{From: "e1", To: "e2", Type: "MAKES"},
			},
		},
	})

	// Unauthenticated and bad token requests are rejected with 401.
	if code, _ := h.do(http.MethodPost, "/mcp", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != http.StatusUnauthorized {
		t.Fatalf("POST /mcp unauth = %d, want 401", code)
	}
	if code, _ := h.do(http.MethodPost, "/mcp", "wrong-secret", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); code != http.StatusUnauthorized {
		t.Fatalf("POST /mcp invalid key = %d, want 401", code)
	}

	// Populate the brain: 1 snapshot before load, 1 loaded graph, 1 snapshot after load,
	// 1 ontology draft, 1 memory record for recall.
	if code, body := h.do(http.MethodPost, "/athanor/snapshots", "op-secret", `{"name":"snap-before","by":"alice"}`); code != http.StatusCreated {
		t.Fatalf("take snap-before: %d %s", code, body)
	}

	c := athanorv1.NewAthanorClient(h.conn)
	jobID := uploadAndCreate(t, h)
	if _, err := c.Load(asKey("op-secret"), &athanorv1.LoadRequest{Job: jobID, Load: "mcp-load"}); err != nil {
		t.Fatalf("Load: %v", err)
	}

	if code, body := h.do(http.MethodPost, "/athanor/snapshots", "op-secret", `{"name":"snap-after","by":"alice"}`); code != http.StatusCreated {
		t.Fatalf("take snap-after: %d %s", code, body)
	}

	if _, err := h.srv.db.SaveMemory(context.Background(), cortexdb.MemorySaveRequest{
		MemoryID: "mem-mcp-1",
		Content:  "Acme Corp manufactures the Anvil product line in Phoenix.",
	}); err != nil {
		t.Fatalf("SaveMemory: %v", err)
	}

	// Connect with the READ-ONLY key; all 8 tools are read-only and must succeed.
	sess := connectMCPClient(t, h.httpAddr, "ro-secret")

	toolsResp, err := sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	wantTools := map[string]bool{
		"athanor_health":        false,
		"athanor_loads":         false,
		"athanor_decisions":     false,
		"athanor_ontologies":    false,
		"athanor_rules":         false,
		"athanor_snapshots":     false,
		"athanor_snapshot_diff": false,
		"athanor_recall":        false,
	}
	for _, tool := range toolsResp.Tools {
		if _, expected := wantTools[tool.Name]; expected {
			wantTools[tool.Name] = true
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
				t.Fatalf("tool %s missing ReadOnlyHint=true", tool.Name)
			}
		}
	}
	for name, seen := range wantTools {
		if !seen {
			t.Fatalf("tools/list missing expected tool %q", name)
		}
	}

	// 1. athanor_health
	health := callMCPJSON(t, sess, "athanor_health", map[string]any{"window_days": 7})
	if int(health["loaded_graphs"].(float64)) != 1 {
		t.Fatalf("athanor_health loaded_graphs = %v, want 1", health["loaded_graphs"])
	}

	// 2. athanor_loads
	loads := callMCPJSON(t, sess, "athanor_loads", map[string]any{})
	if int(loads["count"].(float64)) != 1 {
		t.Fatalf("athanor_loads count = %v, want 1", loads["count"])
	}

	// 3. athanor_decisions
	decisions := callMCPJSON(t, sess, "athanor_decisions", map[string]any{"kind": "load", "limit": 10})
	if int(decisions["count"].(float64)) < 1 {
		t.Fatalf("athanor_decisions count = %v, want >= 1", decisions["count"])
	}

	// 4. athanor_ontologies
	onts := callMCPJSON(t, sess, "athanor_ontologies", map[string]any{})
	if _, ok := onts["versions"]; !ok {
		t.Fatalf("athanor_ontologies missing versions key: %+v", onts)
	}

	// 5. athanor_rules
	rulesOut := callMCPJSON(t, sess, "athanor_rules", map[string]any{"firings_limit": 5})
	if _, ok := rulesOut["rules"]; !ok {
		t.Fatalf("athanor_rules missing rules key: %+v", rulesOut)
	}

	// 6. athanor_snapshots
	snaps := callMCPJSON(t, sess, "athanor_snapshots", map[string]any{})
	if int(snaps["count"].(float64)) != 2 {
		t.Fatalf("athanor_snapshots count = %v, want 2", snaps["count"])
	}

	// 7. athanor_snapshot_diff
	diff := callMCPJSON(t, sess, "athanor_snapshot_diff", map[string]any{
		"from": "snap-before",
		"to":   "snap-after",
	})
	fromSnap, _ := diff["from"].(map[string]any)
	toSnap, _ := diff["to"].(map[string]any)
	if fromSnap["name"] != "snap-before" || toSnap["name"] != "snap-after" {
		t.Fatalf("athanor_snapshot_diff = %+v", diff)
	}
	diffCounts, _ := diff["counts"].(map[string]any)
	if int(diffCounts["added"].(float64)) < 3 {
		t.Fatalf("athanor_snapshot_diff counts = %+v, want >= 3 added", diffCounts)
	}

	// 8. athanor_recall
	recall := callMCPJSON(t, sess, "athanor_recall", map[string]any{
		"query":          "Acme Corp Anvil",
		"top_k_memories": 5,
	})
	rawRecall, _ := json.Marshal(recall)
	if !strings.Contains(string(rawRecall), "Acme Corp") {
		t.Fatalf("athanor_recall did not return stored memory: %s", string(rawRecall))
	}
}

func TestMCPRowConfinementOnConfinedKey(t *testing.T) {
	dir := t.TempDir()
	confinedKeys := `{"keys":[
	  {"id":"operator","secret":"op-secret","clearance":"read-write"},
	  {"id":"bob","secret":"bob-secret","clearance":"read-only","scope":{"user_id":"bob"}}
	]}`
	keyFile := filepath.Join(dir, "keys.json")
	if err := os.WriteFile(keyFile, []byte(confinedKeys), 0o600); err != nil {
		t.Fatalf("write keys: %v", err)
	}
	h := newHarnessWith(t, &fakeRunner{}, keyFile, dir)

	// Operator takes a snapshot; bob (confined to user_id=bob) must not see it.
	if code, body := h.do(http.MethodPost, "/athanor/snapshots", "op-secret", `{"name":"op-only","by":"operator"}`); code != http.StatusCreated {
		t.Fatalf("take snapshot: %d %s", code, body)
	}

	bobSess := connectMCPClient(t, h.httpAddr, "bob-secret")
	snaps := callMCPJSON(t, bobSess, "athanor_snapshots", map[string]any{})
	if int(snaps["count"].(float64)) != 0 {
		t.Fatalf("confined key saw %v snapshots, want 0", snaps["count"])
	}
	decisions := callMCPJSON(t, bobSess, "athanor_decisions", map[string]any{})
	if int(decisions["count"].(float64)) != 0 {
		t.Fatalf("confined key saw %v decisions, want 0", decisions["count"])
	}
}
