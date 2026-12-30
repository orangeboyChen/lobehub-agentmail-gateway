package main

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
	"strings"
	"time"

	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type address struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
}

func addresses(h mail.Header, key string) []address {
	list, _ := h.AddressList(key)
	out := []address{}
	for _, a := range list {
		out = append(out, address{a.Address, a.Name})
	}
	return out
}

type part struct {
	mime string
	data []byte
}

func plain(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	skip := false
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(b.String())
		case html.StartTagToken:
			name, _ := z.TagName()
			skip = string(name) == "style" || string(name) == "script"
		case html.EndTagToken:
			skip = false
		case html.TextToken:
			if !skip {
				b.Write(z.Text())
				b.WriteByte(' ')
			}
		}
	}
}

func parseMail(raw []byte) (object, []part, error) {
	reader, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	h := reader.Header
	subject, _ := h.Subject()
	mid := h.Get("Message-ID")
	refs := strings.Fields(h.Get("References"))
	if len(refs) == 0 && h.Get("In-Reply-To") != "" {
		refs = strings.Fields(h.Get("In-Reply-To"))
	}
	var sender *address
	if list := addresses(h, "From"); len(list) > 0 {
		sender = &list[0]
	}
	parts := []part{}
	meta := []object{}
	var text, body string
	for {
		p, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		data, err := io.ReadAll(p.Body)
		if err != nil {
			return nil, nil, err
		}
		header := mail.HeaderFromMap(map[string][]string{"Content-Type": {p.Header.Get("Content-Type")}, "Content-Disposition": {p.Header.Get("Content-Disposition")}})
		typ, _, _ := header.ContentType()
		_, inline := p.Header.(*mail.InlineHeader)
		switch {
		case inline && typ == "text/plain":
			text += string(data)
		case inline && typ == "text/html":
			body += string(data)
		default:
			_, params, _ := header.ContentDisposition()
			meta = append(meta, object{"index": len(parts), "contentType": typ, "filename": params["filename"], "size": len(data)})
			parts = append(parts, part{typ, data})
		}
	}
	if text == "" {
		text = plain(body)
	}
	return object{"from": sender, "to": addresses(h, "To"), "cc": addresses(h, "Cc"), "bcc": []address{}, "replyTo": addresses(h, "Reply-To"), "subject": subject, "text": text, "html": body, "messageId": mid, "references": refs, "inReplyTo": h.Get("In-Reply-To"), "attachments": meta, "size": len(raw)}, parts, nil
}

func detail(box Inbox, fields object, from, to string) Message {
	msg := Message{ID: id("msg_"), InboxID: box.ID, CreatedAt: time.Now().UTC()}
	fields["id"] = msg.ID
	fields["inboxId"] = box.ID
	fields["receivedAt"] = msg.CreatedAt
	fields["envelope"] = object{"from": from, "to": to}
	fields["read"] = false
	fields["snippet"] = nil
	fields["error"] = nil
	fields["codes"] = []string{}
	fields["links"] = []string{}
	msg.Detail, _ = json.Marshal(fields)
	return msg
}

const maxMail = 25 << 20

func (g *gateway) receive(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !strings.Contains(q.Get("to"), "@") {
		fail(w, 404, "unknown_recipient")
		return
	}
	box, err := active(g.db, q.Get("to"))
	if missing(w, err) {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMail))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(w, 413, "invalid_body")
		} else {
			fail(w, 503, "interrupted_stream")
		}
		return
	}
	fields, _, err := parseMail(raw)
	if err != nil {
		fail(w, 422, "invalid_mime")
		return
	}
	fields["direction"] = "inbound"
	fields["status"] = "received"
	msg := detail(box, fields, q.Get("from"), box.Address)
	msg.Raw = raw
	msg.Fingerprint = hash(append([]byte(box.ID+"\x00"+q.Get("from")+"\x00"), raw...))
	err = g.db.Transaction(func(tx *gorm.DB) error {
		if _, err := active(tx, box.ID); err != nil {
			return err
		}
		var old Message
		err := tx.Where(&Message{Fingerprint: msg.Fingerprint}).Where(clause.Gt{Column: "created_at", Value: time.Now().Add(-24 * time.Hour)}).Select("ID").Take(&old).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err = tx.Create(&msg).Error; err != nil {
			return err
		}
		return tx.Create(&Delivery{ID: id("evt_"), MessageID: msg.ID, Next: time.Now()}).Error
	})
	if !missing(w, err) {
		w.WriteHeader(204)
	}
}

func eventBody(job Delivery, box Inbox, msg Message) []byte {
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

// A single dispatcher owns this SQLite file. A crash leaves the event due.
func (g *gateway) deliver(ctx context.Context) {
	var job Delivery
	if err := g.db.Where(clause.Lte{Column: "next", Value: time.Now()}).Order("next").Take(&job).Error; err != nil {
		return
	}
	var msg Message
	if g.db.Select("ID", "InboxID", "Detail").Take(&msg, Message{ID: job.MessageID}).Error != nil {
		return
	}
	box, err := active(g.db, msg.InboxID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		g.db.Delete(&job)
		return
	}
	if err != nil {
		return
	}
	body := eventBody(job, box, msg)
	req, _ := http.NewRequestWithContext(ctx, "POST", g.callback, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AgentMail-Signature", signature(g.secret, time.Now().Unix(), body))
	resp, err := g.client.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			g.db.Delete(&job)
			return
		}
	}
	job.Attempts++
	job.Next = time.Now().Add(time.Second << min(job.Attempts, 10))
	if job.Attempts == 20 {
		log.Printf("webhook %s still pending after 20 attempts", job.ID)
	}
	if err := g.db.Save(&job).Error; err != nil {
		log.Printf("unable to schedule retry for %s", job.ID)
	}
}
