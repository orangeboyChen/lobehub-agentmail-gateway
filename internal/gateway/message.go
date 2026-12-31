package gateway

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/mail"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

func detail(box store.Inbox, fields object, from, to string) store.Message {
	msg := store.Message{ID: id("msg_"), InboxID: box.ID, CreatedAt: time.Now().UTC()}
	fields["id"] = msg.ID
	fields["inboxId"] = box.ID
	fields["receivedAt"] = msg.CreatedAt
	fields["envelope"] = object{"from": from, "to": to}
	fields["read"] = false
	fields["snippet"] = nil
	if _, ok := fields["error"]; !ok {
		fields["error"] = nil
	}
	fields["codes"] = []string{}
	fields["links"] = []string{}
	msg.Detail, _ = json.Marshal(fields)
	return msg
}

func (g *gateway) read(w http.ResponseWriter, r *http.Request) {
	var msg store.Message
	if missing(w, g.db.Take(&msg, store.Message{ID: r.PathValue("id")}).Error) {
		return
	}
	if _, err := store.Active(g.db, msg.InboxID); missing(w, err) {
		return
	}
	switch {
	case strings.HasSuffix(r.Pattern, "/raw"):
		if len(msg.Raw) == 0 {
			fail(w, 404, "no_source")
			return
		}
		w.Header().Set("Content-Type", "message/rfc822")
		// LobeHub reads this representation to decide whether to wake the agent.
		if r.URL.Query().Get("original") != "1" {
			var status struct{ SuppressWake bool }
			if json.Unmarshal(msg.Detail, &status) == nil && status.SuppressWake {
				w.Write([]byte("X-Auto-Response-Suppress: All\r\n"))
			}
		}
		w.Write(msg.Raw)
	case r.PathValue("index") != "":
		i, err := strconv.Atoi(r.PathValue("index"))
		_, parts, parseErr := mail.Parse(msg.Raw)
		if err != nil || parseErr != nil || i < 0 || i >= len(parts) {
			fail(w, 404, "no_attachment")
			return
		}
		w.Header().Set("Content-Type", parts[i].MIME)
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(parts[i].Data)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Write(msg.Detail)
	}
}
