package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liliang-cn/alchemy/pkg/job"
	"github.com/liliang-cn/athanor/pkg/livedb"
	"github.com/liliang-cn/athanor/pkg/snapshots"
)

func TestWebhookPayloadFormatsAndHMACSignature(t *testing.T) {
	ev := WebhookEvent{
		Event:     webhookEventLivedbDrift,
		Title:     "Schema Drift",
		Message:   "Plan p1 drifted",
		Severity:  "warning",
		Timestamp: time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC),
		Data:      map[string]any{"plan": "p1"},
	}

	// Generic + HMAC-SHA256 verification.
	genericBody, err := formatWebhookPayload(webhookFormatGeneric, ev)
	if err != nil {
		t.Fatalf("generic format: %v", err)
	}
	var decoded WebhookEvent
	if err := json.Unmarshal(genericBody, &decoded); err != nil {
		t.Fatalf("unmarshal generic: %v", err)
	}
	if decoded.Event != webhookEventLivedbDrift || decoded.Title != "Schema Drift" {
		t.Fatalf("decoded generic = %+v", decoded)
	}
	sig := signWebhookPayload("super-secret", genericBody)
	if !strings.HasPrefix(sig, "sha256=") || len(sig) != len("sha256=")+64 {
		t.Fatalf("unexpected signature shape: %q", sig)
	}
	if sig != signWebhookPayload("super-secret", genericBody) {
		t.Fatalf("signature not deterministic")
	}
	if sig == signWebhookPayload("wrong-secret", genericBody) {
		t.Fatalf("signature matched wrong secret")
	}

	// WeCom markdown.
	wecomBody, err := formatWebhookPayload(webhookFormatWeCom, ev)
	if err != nil {
		t.Fatalf("wecom format: %v", err)
	}
	var wecom map[string]any
	if err := json.Unmarshal(wecomBody, &wecom); err != nil {
		t.Fatalf("unmarshal wecom: %v", err)
	}
	if wecom["msgtype"] != "markdown" {
		t.Fatalf("wecom msgtype = %v, want markdown", wecom["msgtype"])
	}
	mdMap, _ := wecom["markdown"].(map[string]any)
	if content, _ := mdMap["content"].(string); !strings.Contains(content, "Schema Drift") {
		t.Fatalf("wecom markdown.content = %q", content)
	}

	// DingTalk markdown.
	dingBody, err := formatWebhookPayload(webhookFormatDingTalk, ev)
	if err != nil {
		t.Fatalf("dingtalk format: %v", err)
	}
	var ding map[string]any
	if err := json.Unmarshal(dingBody, &ding); err != nil {
		t.Fatalf("unmarshal dingtalk: %v", err)
	}
	if ding["msgtype"] != "markdown" {
		t.Fatalf("dingtalk msgtype = %v, want markdown", ding["msgtype"])
	}
	dingMD, _ := ding["markdown"].(map[string]any)
	if dingMD["title"] != "Schema Drift" || !strings.Contains(dingMD["text"].(string), "Plan p1 drifted") {
		t.Fatalf("dingtalk markdown = %+v", dingMD)
	}

	// Feishu interactive card.
	feishuBody, err := formatWebhookPayload(webhookFormatFeishu, ev)
	if err != nil {
		t.Fatalf("feishu format: %v", err)
	}
	var feishu map[string]any
	if err := json.Unmarshal(feishuBody, &feishu); err != nil {
		t.Fatalf("unmarshal feishu: %v", err)
	}
	if feishu["msgtype"] != "interactive" {
		t.Fatalf("feishu msgtype = %v, want interactive", feishu["msgtype"])
	}
	card, _ := feishu["card"].(map[string]any)
	header, _ := card["header"].(map[string]any)
	if header["template"] != "orange" {
		t.Fatalf("feishu warning template = %v, want orange", header["template"])
	}

	// Unsupported format rejected.
	if _, err := (WebhookConfig{URL: "http://example.com", Format: "unknown"}).normalized(); err == nil {
		t.Fatalf("expected invalid webhook format error")
	}
}

func TestWebhookRetryExponentialBackoff(t *testing.T) {
	var attempts atomic.Int32
	var gotSig string
	var gotBody []byte
	var mu sync.Mutex

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		body, _ := io.ReadAll(r.Body)
		if n < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		mu.Lock()
		gotSig = r.Header.Get("X-Athanor-Signature")
		gotBody = body
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	d := newWebhookDispatcher(context.Background(), WebhookConfig{
		URL:    receiver.URL,
		Secret: "retry-secret",
		Format: webhookFormatGeneric,
	})
	d.backoff = 5 * time.Millisecond
	defer d.close()

	err := d.send(context.Background(), WebhookEvent{
		Event:    webhookEventTest,
		Title:    "Retry Test",
		Message:  "Should succeed on 3rd try",
		Severity: "info",
	})
	if err != nil {
		t.Fatalf("send failed after retries: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := signWebhookPayload("retry-secret", gotBody); gotSig != want {
		t.Fatalf("X-Athanor-Signature = %q, want %q", gotSig, want)
	}
}

func TestWebhookTestEndpointAuthAndDelivery(t *testing.T) {
	var mu sync.Mutex
	var received []WebhookEvent
	var receivedSigs []string

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev WebhookEvent
		_ = json.Unmarshal(body, &ev)
		mu.Lock()
		received = append(received, ev)
		receivedSigs = append(receivedSigs, r.Header.Get("X-Athanor-Signature"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer receiver.Close()

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "keys.json")
	if err := os.WriteFile(keyFile, []byte(keysJSON), 0o600); err != nil {
		t.Fatalf("write keys: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv, err := New(ctx, Options{
		DBPath:   filepath.Join(dir, "brain.db"),
		GRPCAddr: "127.0.0.1:0",
		HTTPAddr: "127.0.0.1:0",
		KeyFile:  keyFile,
		Spool:    dir,
		Runner:   &fakeRunner{},
		Webhook: WebhookConfig{
			URL:    receiver.URL,
			Secret: "endpoint-secret",
			Format: webhookFormatGeneric,
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.webhook.backoff = 5 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
		_ = srv.Close()
	})
	_, httpAddr := srv.Addrs()
	h := &harness{t: t, srv: srv, httpAddr: httpAddr}

	// Unauthenticated -> 401.
	if code, _ := h.do(http.MethodPost, "/athanor/webhook/test", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("POST /athanor/webhook/test unauth = %d, want 401", code)
	}
	// Read-only -> 403.
	if code, _ := h.do(http.MethodPost, "/athanor/webhook/test", "ro-secret", ""); code != http.StatusForbidden {
		t.Fatalf("POST /athanor/webhook/test ro = %d, want 403", code)
	}
	// GET -> 405.
	if code, _ := h.do(http.MethodGet, "/athanor/webhook/test", "op-secret", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /athanor/webhook/test = %d, want 405", code)
	}
	// Operator write key -> 200.
	code, body := h.do(http.MethodPost, "/athanor/webhook/test", "op-secret", "")
	if code != http.StatusOK {
		t.Fatalf("POST /athanor/webhook/test op = %d: %s", code, body)
	}

	// Also verify async event emission on LiveDB drift and health alert.
	srv.emitLivedbDrift(livedb.RunReport{
		ID:    "run-1",
		Plan:  "plan-1",
		Drift: []string{"users.email"},
		Gone:  []string{"users.legacy_id"},
	})
	srv.emitHealthAlerts(BrainHealthSummary{
		Healthy:   false,
		CheckedAt: time.Now().UTC(),
		Alerts:    []string{"high orphan ratio"},
	})
	// Also verify notifyingJobStore emits job.needs_review on Hold.
	store := job.New(job.Config{})
	notifying := &notifyingJobStore{
		Store: store,
		onHold: func(jobID string, why job.HoldReason) {
			srv.emitReviewNeeded(jobID, why)
		},
	}
	if _, err := notifying.Create(ctx, "job-hold-1"); err != nil {
		t.Fatalf("create job: %v", err)
	}
	lease, ok, err := notifying.Claim(ctx, "node-1", time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim job: ok=%v err=%v", ok, err)
	}
	if err := notifying.Hold(ctx, lease, job.HoldReview); err != nil {
		t.Fatalf("hold job: %v", err)
	}

	// Wait up to 2s for all 4 events (test, drift, health alert, review needed).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(received)
		mu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	seen := map[string]bool{}
	for i, ev := range received {
		seen[ev.Event] = true
		if !strings.HasPrefix(receivedSigs[i], "sha256=") {
			t.Fatalf("event %s missing HMAC signature header", ev.Event)
		}
	}
	for _, want := range []string{webhookEventTest, webhookEventLivedbDrift, webhookEventHealthAlert, webhookEventReviewNeeded} {
		if !seen[want] {
			t.Fatalf("missing webhook event %q; received=%+v", want, received)
		}
	}
}

func TestScheduledSnapshotsCreateAutoSnapshot(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := New(ctx, Options{
		DBPath:        filepath.Join(dir, "brain.db"),
		GRPCAddr:      "127.0.0.1:0",
		HTTPAddr:      "127.0.0.1:0",
		Spool:         dir,
		Runner:        &fakeRunner{},
		SnapshotEvery: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() {
		cancel()
		_ = srv.Close()
	}()

	var found *snapshots.Snapshot
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		store, err := srv.snapshots()
		if err == nil {
			list, err := store.List(ctx, snapshots.ListQuery{})
			if err == nil {
				for i := range list {
					if strings.HasPrefix(list[i].Name, "auto-") {
						found = &list[i]
						break
					}
				}
			}
		}
		if found != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if found == nil {
		t.Fatalf("expected scheduled auto-* snapshot to be created")
	}
	if found.By != scheduledSnapshotActor || found.Actor != scheduledSnapshotActor {
		t.Fatalf("scheduled snapshot by=%q actor=%q, want %q", found.By, found.Actor, scheduledSnapshotActor)
	}
	// Verify snapshot name matches auto-YYYYMMDD-HHMMSS length (5 + 8 + 1 + 6 = 20).
	if len(found.Name) != len("auto-20060102-150405") {
		t.Fatalf("scheduled snapshot name = %q, want auto-YYYYMMDD-HHMMSS", found.Name)
	}
}
