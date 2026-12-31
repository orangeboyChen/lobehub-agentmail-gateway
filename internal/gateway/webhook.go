package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

func eventBody(job store.Delivery, box store.Inbox, msg store.Message) []byte {
	var summary object
	json.Unmarshal(msg.Detail, &summary)
	for _, key := range []string{"html", "text", "bcc", "cc", "envelope", "error", "inReplyTo", "messageId", "references", "replyTo", "size"} {
		delete(summary, key)
	}
	event := object{"id": job.ID, "type": "message.received", "createdAt": job.CreatedAt, "data": object{"inbox": object{"address": box.Address, "clientId": box.ClientID, "id": box.ID}, "message": summary}}
	body, _ := json.Marshal(event)
	if len(body) > 512<<10 {
		event["data"].(object)["message"] = object{"id": msg.ID, "inboxId": box.ID}
		body, _ = json.Marshal(event)
	}
	return body
}

func signature(secret string, t int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", t)
	mac.Write(body)
	return fmt.Sprintf("t=%d,v1=%x", t, mac.Sum(nil))
}

// Drain a burst without waiting between messages. A failed queue update
// yields to the next poll instead of spinning on the same row.
func (g *gateway) drain(ctx context.Context) {
	for ctx.Err() == nil && g.deliver(ctx) {
	}
}

func (g *gateway) deliver(ctx context.Context) bool {
	var job store.Delivery
	err := g.db.Where(clause.Lte{Column: "next", Value: time.Now()}).
		Where(clause.Or(clause.Eq{Column: "ignored", Value: false}, clause.Eq{Column: "ignored", Value: nil})).
		Order("next").Take(&job).Error
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			log.Printf("cannot read pending deliveries")
		}
		return false
	}
	var msg store.Message
	if g.db.Select("ID", "InboxID", "Detail").Take(&msg, store.Message{ID: job.MessageID}).Error != nil {
		return g.retry(&job)
	}
	box, err := store.Active(g.db, msg.InboxID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return g.db.Delete(&job).Error == nil
	}
	if err != nil {
		return g.retry(&job)
	}
	body := eventBody(job, box, msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.Callback, bytes.NewReader(body))
	if err != nil {
		return g.retry(&job)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AgentMail-Signature", signature(g.Secret, time.Now().Unix(), body))
	resp, err := g.client.Do(req)
	if err != nil {
		return g.retry(&job)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		switch acknowledgement(resp.Body) {
		case "delivered":
			return g.db.Delete(&job).Error == nil
		case "ignored":
			// LobeHub also uses ignored for a duplicate. Keep the receipt
			// without repeatedly trying to wake the same account.
			log.Printf("webhook %s ignored by LobeHub", job.ID)
			return g.db.Model(&job).Update("Ignored", true).Error == nil
		}
		log.Printf("webhook %s received an unrecognized acknowledgement (HTTP %d)", job.ID, resp.StatusCode)
	}
	return g.retry(&job)
}

func acknowledgement(body io.Reader) string {
	var ack struct {
		Outcome string
		Success *bool
	}
	const maxAck = 64 << 10
	data, err := io.ReadAll(io.LimitReader(body, maxAck+1))
	if err != nil || len(data) > maxAck || json.Unmarshal(data, &ack) != nil || ack.Success == nil {
		return ""
	}
	if (ack.Outcome == "delivered" && *ack.Success) || (ack.Outcome == "ignored" && !*ack.Success) {
		return ack.Outcome
	}
	return ""
}

func (g *gateway) retry(job *store.Delivery) bool {
	job.Attempts++
	job.Next = time.Now().Add(time.Second << min(job.Attempts, 10))
	if job.Attempts == 20 {
		log.Printf("webhook %s still pending after 20 attempts", job.ID)
	}
	if err := g.db.Save(job).Error; err != nil {
		log.Printf("unable to schedule retry for %s", job.ID)
		return false
	}
	return true
}
