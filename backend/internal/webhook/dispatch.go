// Package webhook provides fire-and-forget HTTP webhook dispatch with HMAC-SHA256 signing.
// Port of webhook_dispatch.py.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"go.uber.org/zap"

	"github.com/globussoft/callified-backend/internal/db"
)

// Dispatcher fans out webhook events to all registered org endpoints.
type Dispatcher struct {
	database    *db.DB
	client      *http.Client
	log         *zap.Logger
	retryDelays []time.Duration
}

// New creates a Dispatcher with a 10-second HTTP timeout per delivery.
func New(database *db.DB, log *zap.Logger) *Dispatcher {
	return &Dispatcher{
		database:    database,
		client:      &http.Client{Timeout: 10 * time.Second},
		log:         log,
		retryDelays: []time.Duration{time.Second, 3 * time.Second},
	}
}

// Dispatch sends event+data to all active webhooks for the org asynchronously.
// It is fire-and-forget: returns immediately; each delivery runs in its own goroutine.
func (d *Dispatcher) Dispatch(ctx context.Context, orgID int64, event string, data any) {
	hooks, err := d.database.GetActiveWebhooksForEvent(orgID, event)
	if err != nil {
		d.log.Warn("webhook dispatch: fetch hooks", zap.Error(err))
		return
	}
	for _, wh := range hooks {
		wh := wh
		go d.deliver(wh, event, data)
	}
}

func (d *Dispatcher) deliver(wh db.Webhook, event string, data any) {
	payload := map[string]any{
		"event":     event,
		"org_id":    wh.OrgID,
		"timestamp": time.Now().Unix(),
		"data":      data,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		d.log.Warn("webhook deliver: marshal", zap.Error(err))
		return
	}

	// Reuse identical signed bytes and a stable delivery identifier on retries.
	// The CRM can additionally deduplicate completed web-sim calls by stream_sid.
	deliveryHash := sha256.Sum256(append([]byte(fmt.Sprint(wh.ID)+":"), body...))
	for attempt := 0; attempt <= len(d.retryDelays); attempt++ {
		if attempt > 0 {
			time.Sleep(d.retryDelays[attempt-1])
		}
		req, err := http.NewRequest(http.MethodPost, wh.URL, bytes.NewReader(body))
		if err != nil {
			d.log.Warn("webhook deliver: create request", zap.Error(err))
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Callified-Event", event)
		req.Header.Set("X-Callified-Delivery-ID", hex.EncodeToString(deliveryHash[:]))
		if wh.SecretKey != "" {
			req.Header.Set("X-Callified-Signature", computeHMAC(wh.SecretKey, body))
		}
		resp, err := d.client.Do(req)
		statusCode, message := 0, ""
		if err != nil {
			message = err.Error()
		} else {
			statusCode = resp.StatusCode
			_, _ = io.CopyN(io.Discard, resp.Body, 4096)
			_ = resp.Body.Close()
			if statusCode < 200 || statusCode >= 300 {
				message = fmt.Sprintf("HTTP %d", statusCode)
			}
		}
		if d.database != nil {
			if logErr := d.database.LogWebhookDelivery(wh.ID, event, statusCode, message); logErr != nil {
				d.log.Warn("webhook deliver: log failure", zap.Error(logErr))
			}
		}
		if statusCode >= 200 && statusCode < 300 {
			d.log.Info("webhook delivered", zap.Int64("webhook_id", wh.ID), zap.String("event", event), zap.Int("attempt", attempt+1))
			return
		}
		d.log.Warn("webhook delivery failed", zap.Int64("webhook_id", wh.ID), zap.Int("status", statusCode), zap.Int("attempt", attempt+1))
		if err == nil && statusCode != 408 && statusCode != 429 && statusCode < 500 {
			return // Invalid credentials/payloads require configuration changes.
		}
	}
}

// computeHMAC returns hex(HMAC-SHA256(secret, payload)).
func computeHMAC(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature validates a webhook signature header value against the payload.
func VerifySignature(secret string, payload []byte, sig string) bool {
	return hmac.Equal([]byte(computeHMAC(secret, payload)), []byte(sig))
}
