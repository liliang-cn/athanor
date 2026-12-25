package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/liliang-cn/alchemy/pkg/job"
	"github.com/liliang-cn/athanor/pkg/livedb"
	"github.com/liliang-cn/athanor/pkg/snapshots"
	"github.com/liliang-cn/cortexdb/v2/pkg/authz"
)

// Operational event webhooks and scheduled snapshots.
//
// Athanor can push high-signal operational events (jobs held for review,
// LiveDB schema drift/gone columns, and brain health alerts) to a generic JSON
// webhook or to WeCom, DingTalk, or Feishu bots. Delivery is asynchronous so
// request latency never depends on a downstream webhook receiver, with 3x
// exponential backoff retry.

const (
	webhookFormatGeneric  = "generic"
	webhookFormatWeCom    = "wecom"
	webhookFormatDingTalk = "dingtalk"
	webhookFormatFeishu   = "feishu"

	webhookOperation = "athanor.webhook"

	webhookEventReviewNeeded = "job.needs_review"
	webhookEventLivedbDrift  = "livedb.schema_drift"
	webhookEventHealthAlert  = "health.alert"
	webhookEventTest         = "webhook.test"

	webhookQueueSize       = 64
	webhookMaxAttempts     = 3
	webhookDefaultBackoff  = 500 * time.Millisecond
	webhookRequestTimeout  = 10 * time.Second
	scheduledSnapshotActor = "athanor-scheduler"
)

// WebhookConfig configures operational webhook notifications.
type WebhookConfig struct {
	// URL is the target HTTP(S) endpoint. Empty disables webhook delivery.
	URL string
	// Secret, when set, signs payloads with HMAC-SHA256 in the
	// X-Athanor-Signature: sha256=<hex> request header.
	Secret string
	// Format selects the payload shape: "generic" (default), "wecom",
	// "dingtalk", or "feishu".
	Format string
}

// normalized returns a validated copy of WebhookConfig with defaults filled.
func (c WebhookConfig) normalized() (WebhookConfig, error) {
	c.URL = strings.TrimSpace(c.URL)
	c.Format = strings.ToLower(strings.TrimSpace(c.Format))
	if c.Format == "" {
		c.Format = webhookFormatGeneric
	}
	switch c.Format {
	case webhookFormatGeneric, webhookFormatWeCom, webhookFormatDingTalk, webhookFormatFeishu:
		return c, nil
	default:
		return WebhookConfig{}, fmt.Errorf("athanor: unsupported webhook format %q (expected generic, wecom, dingtalk, or feishu)", c.Format)
	}
}

// WebhookEvent is the canonical operational event payload.
type WebhookEvent struct {
	Event     string         `json:"event"`
	Title     string         `json:"title"`
	Message   string         `json:"message"`
	Severity  string         `json:"severity"`
	Timestamp time.Time      `json:"timestamp"`
	Data      map[string]any `json:"data,omitempty"`
}

// webhookDispatcher delivers operational events asynchronously with retry.
type webhookDispatcher struct {
	cfg     WebhookConfig
	client  *http.Client
	backoff time.Duration

	mu     sync.Mutex
	closed bool
	queue  chan WebhookEvent
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func newWebhookDispatcher(parent context.Context, cfg WebhookConfig) *webhookDispatcher {
	if cfg.URL == "" {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	d := &webhookDispatcher{
		cfg:     cfg,
		client:  &http.Client{Timeout: webhookRequestTimeout},
		backoff: webhookDefaultBackoff,
		queue:   make(chan WebhookEvent, webhookQueueSize),
		cancel:  cancel,
	}
	d.wg.Add(1)
	go d.run(ctx)
	return d
}

func (d *webhookDispatcher) run(ctx context.Context) {
	defer d.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-d.queue:
			if err := d.send(ctx, ev); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("athanor: webhook %s failed after retries: %v", ev.Event, err)
			}
		}
	}
}

// emit queues an event without blocking callers.
func (d *webhookDispatcher) emit(ev WebhookEvent) {
	if d == nil {
		return
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	select {
	case d.queue <- ev:
	default:
		log.Printf("athanor: webhook queue full; dropping %s event", ev.Event)
	}
	d.mu.Unlock()
}

// send delivers one event synchronously with up to 3x exponential backoff retry.
func (d *webhookDispatcher) send(ctx context.Context, ev WebhookEvent) error {
	if d == nil {
		return errors.New("webhook is not configured")
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	body, err := formatWebhookPayload(d.cfg.Format, ev)
	if err != nil {
		return fmt.Errorf("format webhook payload: %w", err)
	}
	sig := ""
	if d.cfg.Secret != "" {
		sig = signWebhookPayload(d.cfg.Secret, body)
	}

	var lastErr error
	for attempt := 1; attempt <= webhookMaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		lastErr = d.postOnce(ctx, body, sig)
		if lastErr == nil {
			return nil
		}
		if attempt == webhookMaxAttempts {
			break
		}
		delay := d.backoff << (attempt - 1)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return lastErr
}

func (d *webhookDispatcher) postOnce(ctx context.Context, body []byte, signature string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "athanor-webhook/1")
	if signature != "" {
		req.Header.Set("X-Athanor-Signature", signature)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook receiver returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (d *webhookDispatcher) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	d.mu.Unlock()
	d.cancel()
	d.wg.Wait()
}

// signWebhookPayload returns the X-Athanor-Signature header value
// ("sha256=<hex>") for body under secret.
func signWebhookPayload(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// formatWebhookPayload encodes ev for generic, wecom, dingtalk, or feishu.
func formatWebhookPayload(format string, ev WebhookEvent) ([]byte, error) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	md := renderWebhookMarkdown(ev)
	switch format {
	case "", webhookFormatGeneric:
		return json.Marshal(ev)
	case webhookFormatWeCom:
		return json.Marshal(map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"content": md,
			},
		})
	case webhookFormatDingTalk:
		return json.Marshal(map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"title": ev.Title,
				"text":  md,
			},
		})
	case webhookFormatFeishu:
		template := "blue"
		switch ev.Severity {
		case "alert", "error":
			template = "red"
		case "warning":
			template = "orange"
		}
		return json.Marshal(map[string]any{
			"msgtype": "interactive",
			"card": map[string]any{
				"header": map[string]any{
					"title": map[string]string{
						"tag":     "plain_text",
						"content": ev.Title,
					},
					"template": template,
				},
				"elements": []map[string]any{
					{
						"tag":     "markdown",
						"content": md,
					},
				},
			},
		})
	default:
		return nil, fmt.Errorf("unsupported webhook format %q", format)
	}
}

func renderWebhookMarkdown(ev WebhookEvent) string {
	var b strings.Builder
	b.WriteString("### ")
	b.WriteString(ev.Title)
	b.WriteString("\n")
	b.WriteString(ev.Message)
	b.WriteString("\n- **Event**: `")
	b.WriteString(ev.Event)
	b.WriteString("`\n- **Severity**: ")
	b.WriteString(ev.Severity)
	b.WriteString("\n- **Time**: ")
	b.WriteString(ev.Timestamp.UTC().Format(time.RFC3339))
	if len(ev.Data) > 0 {
		keys := make([]string, 0, len(ev.Data))
		for k := range ev.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("\n- **")
			b.WriteString(k)
			b.WriteString("**: ")
			fmt.Fprintf(&b, "%v", ev.Data[k])
		}
	}
	return b.String()
}

// handleWebhookTest serves POST /athanor/webhook/test (write key required).
func (s *Server) handleWebhookTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpError(w, http.StatusMethodNotAllowed, "POST /athanor/webhook/test sends a test operational notification")
		return
	}
	key, code, msg := s.requestKey(r)
	if code != 0 {
		httpError(w, code, msg)
		return
	}
	if err := key.AuthorizeOperation(webhookOperation, authz.Method{Access: authz.Write}); err != nil {
		httpError(w, http.StatusForbidden, err.Error())
		return
	}
	if s.webhook == nil {
		httpError(w, http.StatusBadRequest, "webhook is not configured: set -webhook-url or ATHANOR_WEBHOOK_URL")
		return
	}
	ev := WebhookEvent{
		Event:     webhookEventTest,
		Title:     "Athanor Webhook Test",
		Message:   "Test operational notification triggered by " + key.ID,
		Severity:  "info",
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"actor":  key.ID,
			"format": s.webhook.cfg.Format,
		},
	}
	if err := s.webhook.send(r.Context(), ev); err != nil {
		httpError(w, http.StatusBadGateway, "webhook delivery failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "event": ev})
}

func reviewNeededWebhookEvent(jobID string, why job.HoldReason) WebhookEvent {
	reason := why.String()
	return WebhookEvent{
		Event:     webhookEventReviewNeeded,
		Title:     "Athanor Job Needs Review",
		Message:   fmt.Sprintf("Job %s entered NEEDS_REVIEW (%s) and requires operator judgement.", jobID, reason),
		Severity:  "warning",
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"job_id": jobID,
			"reason": reason,
			"state":  "JOB_STATE_NEEDS_REVIEW",
		},
	}
}

func (s *Server) emitReviewNeeded(jobID string, why job.HoldReason) {
	if s.webhook == nil {
		return
	}
	s.webhook.emit(reviewNeededWebhookEvent(jobID, why))
}

func (s *Server) emitLivedbDrift(report livedb.RunReport) {
	if s.webhook == nil || (len(report.Drift) == 0 && len(report.Gone) == 0) {
		return
	}
	s.webhook.emit(WebhookEvent{
		Event:     webhookEventLivedbDrift,
		Title:     "Athanor LiveDB Schema Drift Detected",
		Message:   fmt.Sprintf("LiveDB plan %s reported %d drifted and %d gone column(s).", report.Plan, len(report.Drift), len(report.Gone)),
		Severity:  "warning",
		Timestamp: time.Now().UTC(),
		Data: map[string]any{
			"plan":  report.Plan,
			"run":   report.ID,
			"drift": report.Drift,
			"gone":  report.Gone,
		},
	})
}

func (s *Server) emitHealthAlerts(summary BrainHealthSummary) {
	if s.webhook == nil || len(summary.Alerts) == 0 {
		return
	}
	s.webhook.emit(WebhookEvent{
		Event:     webhookEventHealthAlert,
		Title:     "Athanor Brain Health Alert",
		Message:   fmt.Sprintf("Brain health reported %d alert(s): %s", len(summary.Alerts), strings.Join(summary.Alerts, "; ")),
		Severity:  "alert",
		Timestamp: summary.CheckedAt,
		Data: map[string]any{
			"healthy": summary.Healthy,
			"alerts":  summary.Alerts,
		},
	})
}

// notifyingJobStore wraps a job.Store to invoke onHold whenever a job enters
// JOB_STATE_NEEDS_REVIEW.
type notifyingJobStore struct {
	job.Store
	onHold func(jobID string, why job.HoldReason)
}

func (n *notifyingJobStore) Hold(ctx context.Context, l job.Lease, why job.HoldReason) error {
	err := n.Store.Hold(ctx, l, why)
	if err == nil && n.onHold != nil {
		n.onHold(l.Job.ID, why)
	}
	return err
}

// Ensure notifyingJobStore satisfies job.Store at compile time.
var _ job.Store = (*notifyingJobStore)(nil)

// startSnapshotScheduler starts the background periodic snapshot goroutine
// when Options.SnapshotEvery > 0. Stopped cleanly by stopBackground.
func (s *Server) startSnapshotScheduler() {
	if s.opts.SnapshotEvery <= 0 {
		return
	}
	ctx := s.followContext()
	every := s.opts.SnapshotEvery
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				s.takeScheduledSnapshot(ctx, now.UTC())
			}
		}
	}()
}

func (s *Server) takeScheduledSnapshot(ctx context.Context, at time.Time) {
	if ctx.Err() != nil {
		return
	}
	store, err := s.snapshots()
	if err != nil {
		log.Printf("athanor: scheduler: snapshots unavailable: %v", err)
		return
	}
	name := "auto-" + at.Format("20060102-150405")
	snap, err := store.Take(ctx, snapshots.Taking{
		Name:    name,
		By:      scheduledSnapshotActor,
		Actor:   scheduledSnapshotActor,
		Note:    "scheduled automatic snapshot",
		Replace: true,
		Footing: s.footing(ctx),
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("athanor: scheduler: snapshot %s: %v", name, err)
		}
		return
	}
	if _, err := s.recordSnapshot(ctx, snap, snapshotTake); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("athanor: scheduler: ledger snapshot %s: %v", snap.Name, err)
	}
}
