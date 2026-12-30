package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strings"
)

//go:generate mockgen -source=outgoing.go -destination=sender_mock_test.go -package=main

// Sender submits outbound mail and returns the provider message ID and status.
type Sender interface {
	Send(context.Context, Payload) (string, string, error)
}

// Payload holds the Email Sending request for one message.
type Payload struct {
	From    string            `json:"from"`
	To      []string          `json:"to"`
	Subject string            `json:"subject"`
	Text    string            `json:"text,omitempty"`
	HTML    string            `json:"html,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

type cloudflare struct {
	client          *http.Client
	endpoint, token string
}

func (c cloudflare) Send(ctx context.Context, p Payload) (string, string, error) {
	body, _ := json.Marshal(p)
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var response struct {
		Success bool
		Result  struct {
			ID                string `json:"message_id"`
			Queued, Delivered []string
		}
	}
	result := &response.Result
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&response) != nil || !response.Success || result.ID == "" {
		return "", "", errors.New("sending failed or outcome unknown")
	}
	if len(result.Delivered) > 0 {
		return result.ID, "delivered", nil
	}
	if len(result.Queued) > 0 {
		return result.ID, "queued", nil
	}
	return result.ID, "failed", errors.New("recipient rejected or suppressed")
}

type original struct {
	From                          *address
	To, ReplyTo                   []address
	Subject, MessageID, Direction string
	References                    []string
}

func reply(p *Payload, msg Message) []string {
	var parent original
	json.Unmarshal(msg.Detail, &parent)
	p.Subject = parent.Subject
	if !strings.HasPrefix(strings.ToLower(p.Subject), "re:") {
		p.Subject = "Re: " + p.Subject
	}
	switch {
	case parent.Direction == "outbound" && len(parent.To) > 0:
		p.To = []string{parent.To[0].Address}
	case len(parent.ReplyTo) > 0:
		p.To = []string{parent.ReplyTo[0].Address}
	case parent.From != nil:
		p.To = []string{parent.From.Address}
	}
	refs := parent.References
	if parent.MessageID != "" {
		refs = append(refs, parent.MessageID)
		p.Headers = map[string]string{"In-Reply-To": parent.MessageID, "References": strings.Join(refs, " ")}
	}
	return refs
}

func (g *gateway) send(w http.ResponseWriter, r *http.Request) {
	var input struct {
		To                  []string
		Subject, Text, HTML string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMail)).Decode(&input) != nil || input.Text == "" && input.HTML == "" {
		fail(w, 422, "invalid_body")
		return
	}
	p := Payload{Text: input.Text, HTML: input.HTML}
	key := r.PathValue("inbox")
	refs := []string{}
	if key == "" {
		var parent Message
		if missing(w, g.db.Select("InboxID", "Detail").Take(&parent, Message{ID: r.PathValue("id")}).Error) {
			return
		}
		key = parent.InboxID
		refs = reply(&p, parent)
	} else {
		p.To = input.To
		p.Subject = input.Subject
	}
	box, err := active(g.db, key)
	if missing(w, err) {
		return
	}
	if len(p.To) != 1 || strings.ContainsAny(p.Subject+p.Headers["References"], "\r\n") {
		fail(w, 422, "invalid_message")
		return
	}
	if strings.ContainsAny(p.To[0], "\r\n") {
		fail(w, 422, "invalid_recipient")
		return
	}
	recipient, err := mail.ParseAddress(strings.TrimSpace(p.To[0]))
	if err != nil {
		fail(w, 422, "invalid_recipient")
		return
	}
	// ParseAddress unquotes the local part. Serialize it again so quoted
	// spaces and special characters survive normalization and later replies.
	recipient.Name = ""
	p.To[0] = strings.TrimSuffix(strings.TrimPrefix(recipient.String(), "<"), ">")
	p.From = box.Address
	msg := detail(box, object{"direction": "outbound", "from": address{Address: p.From}, "to": []address{{Address: p.To[0]}}, "subject": p.Subject, "html": p.HTML, "text": p.Text, "references": refs, "inReplyTo": p.Headers["In-Reply-To"], "status": "pending", "attachments": []part{}, "replyTo": []address{}, "cc": []address{}, "bcc": []address{}, "size": len(p.Text) + len(p.HTML)}, p.From, p.To[0])
	if missing(w, g.db.Create(&msg).Error) {
		return
	}
	mid, status, sendErr := g.sender.Send(r.Context(), p)
	var fields object
	json.Unmarshal(msg.Detail, &fields)
	fields["messageId"] = mid
	if status == "" {
		status = "unknown"
	}
	fields["status"] = status
	msg.Detail, _ = json.Marshal(fields)
	if missing(w, g.db.Save(&msg).Error) {
		return
	}
	if sendErr != nil {
		fail(w, 502, "sending_failed")
		return
	}
	write(w, 200, fields)
}
