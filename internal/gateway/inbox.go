package gateway

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/config"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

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
	var box store.Inbox
	invalid := errors.New("invalid local part")
	conflict := errors.New("address reserved")
	err := g.db.Transaction(func(tx *gorm.DB) error {
		var prior store.Inbox
		err := tx.Where(&store.Inbox{ActiveClient: &client}).Take(&prior).Error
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
			if !matches || !config.ValidSuffix(rest) {
				if !validLocalPart(name + g.Suffix) {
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
		local := name + g.Suffix
		if !validLocalPart(local) {
			return invalid
		}
		address := local + "@" + g.Domain
		// A released address can have several historical rows. Only the
		// active address index identifies the current mailbox.
		if _, err := store.Active(tx, address); err == nil {
			return conflict
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		var held store.Inbox
		err = tx.Where(&store.Inbox{Address: address}).Take(&held).Error
		if err == nil && held.Owner != in.OwnerID {
			return conflict
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		box = store.Inbox{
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
		store.Inbox
		Metadata object `json:"metadata"`
	}{box, object{}})
}

func (g *gateway) release(w http.ResponseWriter, r *http.Request) {
	err := g.db.Transaction(func(tx *gorm.DB) error {
		box, err := store.Active(tx, r.PathValue("inbox"))
		if err != nil {
			return err
		}
		return tx.Model(&box).Select("ActiveAddress", "ActiveClient").Updates(store.Inbox{}).Error
	})
	if !missing(w, err) {
		w.WriteHeader(204)
	}
}
