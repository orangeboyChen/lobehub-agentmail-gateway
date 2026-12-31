package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	stdmail "net/mail"
	"strings"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/mail"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

//go:generate mockgen -source=outgoing.go -destination=sender_mock_test.go -package=gateway

// Sender submits outbound mail and returns the provider message ID and status.
type Sender interface {
	Send(context.Context, mail.Payload) (string, string, error)
}

type original struct {
	From                          *mail.Address
	To, ReplyTo                   []mail.Address
	Subject, MessageID, Direction string
	References                    []string
}

func reply(p *mail.Payload, msg store.Message) []string {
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
	p := mail.Payload{Text: input.Text, HTML: input.HTML}
	key := r.PathValue("inbox")
	refs := []string{}
	if key == "" {
		var parent store.Message
		if missing(w, g.db.Select("InboxID", "Detail").Take(&parent, store.Message{ID: r.PathValue("id")}).Error) {
			return
		}
		key = parent.InboxID
		refs = reply(&p, parent)
	} else {
		p.To = input.To
		p.Subject = input.Subject
	}
	box, err := store.Active(g.db, key)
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
	recipient, err := stdmail.ParseAddress(strings.TrimSpace(p.To[0]))
	if err != nil {
		fail(w, 422, "invalid_recipient")
		return
	}
	// ParseAddress unquotes the local part. Serialize it again so quoted
	// spaces and special characters survive normalization and later replies.
	recipient.Name = ""
	p.To[0] = strings.TrimSuffix(strings.TrimPrefix(recipient.String(), "<"), ">")
	p.From = box.Address
	msg := detail(box, object{"direction": "outbound", "from": mail.Address{Address: p.From}, "to": []mail.Address{{Address: p.To[0]}}, "subject": p.Subject, "html": p.HTML, "text": p.Text, "references": refs, "inReplyTo": p.Headers["In-Reply-To"], "status": "pending", "attachments": []object{}, "replyTo": []mail.Address{}, "cc": []mail.Address{}, "bcc": []mail.Address{}, "size": len(p.Text) + len(p.HTML)}, p.From, p.To[0])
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
