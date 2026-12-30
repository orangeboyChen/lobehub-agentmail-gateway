package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Inbox records an address reservation and its active routing keys.
type Inbox struct {
	ID            string    `json:"id" gorm:"primaryKey"`
	Address       string    `json:"address" gorm:"index"`
	ClientID      string    `json:"clientId"`
	DisplayName   string    `json:"displayName"`
	EndUserID     string    `json:"endUserId"`
	CreatedAt     time.Time `json:"createdAt"`
	Owner         string    `json:"-"`
	ActiveAddress *string   `json:"-" gorm:"uniqueIndex"`
	ActiveClient  *string   `json:"-" gorm:"uniqueIndex"`
}

// Message stores the API detail and original MIME source for inbound mail.
type Message struct {
	ID          string `gorm:"primaryKey"`
	InboxID     string `gorm:"index"`
	Detail      []byte
	Raw         []byte
	Fingerprint string `gorm:"index"`
	CreatedAt   time.Time
}

// Delivery tracks the next signed webhook attempt for a stored message.
type Delivery struct {
	ID        string `gorm:"primaryKey"`
	MessageID string `gorm:"uniqueIndex"`
	Ignored   bool
	Attempts  int
	Next      time.Time `gorm:"index"`
	CreatedAt time.Time
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, code string) {
	write(w, status, object{"error": object{"code": code, "message": code}})
}

type object = map[string]any

func id(prefix string) string { return prefix + rand.Text() }
func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

var localPart = regexp.MustCompile(`^[a-z0-9_-][a-z0-9_.-]*$`)

func validLocalPart(local string) bool {
	return len(local) <= 64 && localPart.MatchString(local) && !strings.Contains(local, "..") && !strings.HasSuffix(local, ".")
}

func (g *gateway) create(w http.ResponseWriter, r *http.Request) {
	var in struct{ ClientID, OwnerID, EndUserID, DisplayName, Username string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&in) != nil || in.ClientID == "" || in.OwnerID == "" {
		fail(w, 422, "validation_error")
		return
	}
	name := strings.ToLower(in.Username)
	if name == "" {
		name = hash([]byte(in.ClientID))[:12]
	}
	client := in.ClientID
	var box Inbox
	invalid := errors.New("invalid local part")
	conflict := errors.New("address reserved")
	err := g.db.Transaction(func(tx *gorm.DB) error {
		var prior Inbox
		err := tx.Where(&Inbox{ActiveClient: &client}).Take(&prior).Error
		if err == nil {
			// A retry must keep the issued ID and address even after the
			// domain or suffix changes. Only active reservations participate.
			if prior.Owner != in.OwnerID {
				return conflict
			}
			// Older rows have no separate username field. Match the requested
			// prefix against the issued local part, never the current suffix.
			issued, _, _ := strings.Cut(prior.Address, "@")
			rest, matches := strings.CutPrefix(issued, name)
			if !matches || !suffixPattern.MatchString(rest) {
				if !validLocalPart(name + g.suffix) {
					return invalid
				}
				return conflict
			}
			box = prior
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		local := name + g.suffix
		if !validLocalPart(local) {
			return invalid
		}
		address := local + "@" + g.domain
		// A released address can have several historical rows. Only the
		// active address index identifies the current mailbox.
		if _, err := active(tx, address); err == nil {
			return conflict
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var held Inbox
		err = tx.Where(&Inbox{Address: address}).Take(&held).Error
		if err == nil && held.Owner != in.OwnerID {
			return conflict
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		box = Inbox{
			ID: id("inb_"), ClientID: client, Owner: in.OwnerID, Address: address,
			EndUserID: in.EndUserID, DisplayName: in.DisplayName,
			ActiveAddress: &address, ActiveClient: &client,
		}
		return tx.Create(&box).Error
	})
	if errors.Is(err, invalid) {
		fail(w, 422, "invalid_username")
		return
	}
	if errors.Is(err, conflict) {
		fail(w, 409, "identifier_taken")
		return
	}
	if err != nil {
		fail(w, 500, "storage_error")
		return
	}
	write(w, 200, struct {
		Inbox
		Metadata object `json:"metadata"`
	}{box, object{}})
}

func active(db *gorm.DB, key string) (Inbox, error) {
	var box Inbox
	var filter Inbox
	if strings.Contains(key, "@") {
		key = strings.ToLower(key)
		filter.ActiveAddress = &key
	} else {
		filter.ID = key
	}
	err := db.Where(&filter).Take(&box).Error
	if err == nil && box.ActiveAddress == nil {
		err = gorm.ErrRecordNotFound
	}
	return box, err
}

func missing(w http.ResponseWriter, err error) bool {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		fail(w, 404, "not_found")
	} else if err != nil {
		fail(w, 500, "storage_error")
	}
	return err != nil
}

func (g *gateway) release(w http.ResponseWriter, r *http.Request) {
	err := g.db.Transaction(func(tx *gorm.DB) error {
		box, err := active(tx, r.PathValue("inbox"))
		if err != nil {
			return err
		}
		return tx.Model(&box).Select("ActiveAddress", "ActiveClient").Updates(Inbox{}).Error
	})
	if !missing(w, err) {
		w.WriteHeader(204)
	}
}

func (g *gateway) read(w http.ResponseWriter, r *http.Request) {
	var msg Message
	if missing(w, g.db.Take(&msg, Message{ID: r.PathValue("id")}).Error) {
		return
	}
	if _, err := active(g.db, msg.InboxID); missing(w, err) {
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
		_, parts, parseErr := parseMail(msg.Raw)
		if err != nil || parseErr != nil || i < 0 || i >= len(parts) {
			fail(w, 404, "no_attachment")
			return
		}
		w.Header().Set("Content-Type", parts[i].mime)
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(parts[i].data)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Write(msg.Detail)
	}
}
