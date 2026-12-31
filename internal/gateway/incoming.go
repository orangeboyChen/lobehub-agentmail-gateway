package gateway

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/mail"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

const maxMail = 25 << 20

func (g *gateway) receive(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !strings.Contains(q.Get("to"), "@") {
		fail(w, 404, "unknown_recipient")
		return
	}
	box, err := store.Active(g.db, q.Get("to"))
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
	fields, _, err := mail.Parse(raw)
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
		if _, err := store.Active(tx, box.ID); err != nil {
			return err
		}
		var old store.Message
		err := tx.Where(&store.Message{Fingerprint: msg.Fingerprint}).Where(clause.Gt{Column: "created_at", Value: time.Now().Add(-24 * time.Hour)}).Select("ID").Take(&old).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err = tx.Create(&msg).Error; err != nil {
			return err
		}
		return tx.Create(&store.Delivery{ID: id("evt_"), MessageID: msg.ID, Next: time.Now()}).Error
	})
	if !missing(w, err) {
		w.WriteHeader(204)
	}
}
