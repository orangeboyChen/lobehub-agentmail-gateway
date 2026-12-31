package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3/gormlite"
	. "github.com/onsi/gomega"
	"gorm.io/gorm"
)

// Verify that moving the models out of the executable package does not rename
// database tables or indexes that existing installations rely on.
func TestSchemaCompatibility(t *testing.T) {
	g := NewWithT(t)
	db, err := Open(gormlite.Open(filepath.Join(t.TempDir(), "mail.db")))
	g.Expect(err).NotTo(HaveOccurred())
	pool, err := db.DB()
	g.Expect(err).NotTo(HaveOccurred())
	t.Cleanup(func() { pool.Close() })
	for _, tc := range []struct {
		model   any
		table   string
		indexes []string
	}{
		{&Inbox{}, "inboxes", []string{"idx_inboxes_address", "idx_inboxes_active_address", "idx_inboxes_active_client"}},
		{&Message{}, "messages", []string{"idx_messages_inbox_id", "idx_messages_fingerprint"}},
		{&Delivery{}, "deliveries", []string{"idx_deliveries_message_id", "idx_deliveries_next"}},
	} {
		g.Expect(db.Migrator().HasTable(tc.table)).To(BeTrue(), tc.table)
		for _, index := range tc.indexes {
			g.Expect(db.Migrator().HasIndex(tc.model, index)).To(BeTrue(), index)
		}
	}
}

// The previous schema had no release timestamp. Keep that exact representation
// in this fixture so a test exercises AutoMigrate on a genuine old table.
type legacyInbox struct {
	ID            string `gorm:"primaryKey"`
	Address       string `gorm:"index"`
	ClientID      string
	DisplayName   string
	EndUserID     string
	CreatedAt     time.Time
	Owner         string
	ActiveAddress *string `gorm:"uniqueIndex"`
	ActiveClient  *string `gorm:"uniqueIndex"`
}

func (legacyInbox) TableName() string { return "inboxes" }

func TestLegacyReleaseMigration(t *testing.T) {
	g := NewWithT(t)
	path := filepath.Join(t.TempDir(), "legacy.db")
	old, err := gorm.Open(gormlite.Open(path), &gorm.Config{})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(old.AutoMigrate(&legacyInbox{})).To(Succeed())
	g.Expect(old.Migrator().HasColumn(&legacyInbox{}, "released_at")).To(BeFalse())
	address, client := "active@example.org", "active-client"
	g.Expect(old.Create(&legacyInbox{ID: "legacy-live", Address: address, ClientID: client, Owner: "owner", ActiveAddress: &address, ActiveClient: &client}).Error).To(Succeed())
	g.Expect(old.Create(&legacyInbox{ID: "legacy-released", Address: "released@example.org", ClientID: "old-client", Owner: "owner"}).Error).To(Succeed())
	pool, err := old.DB()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(pool.Close()).To(Succeed())
	before := time.Now().UTC().Truncate(time.Microsecond)
	openAndRead := func() (Inbox, Inbox) {
		db, err := Open(gormlite.Open(path))
		g.Expect(err).NotTo(HaveOccurred())
		p, err := db.DB()
		g.Expect(err).NotTo(HaveOccurred())
		defer p.Close()
		var live, released Inbox
		g.Expect(db.Take(&live, Inbox{ID: "legacy-live"}).Error).To(Succeed())
		g.Expect(db.Take(&released, Inbox{ID: "legacy-released"}).Error).To(Succeed())
		g.Expect(live.ActiveAddress).To(Equal(&address))
		g.Expect(live.ActiveClient).To(Equal(&client))
		g.Expect(live.ReleasedAt).To(BeNil())
		g.Expect(released.ActiveAddress).To(BeNil())
		g.Expect(released.ActiveClient).To(BeNil())
		g.Expect(released.ReleasedAt).NotTo(BeNil())
		g.Expect(released.ReleasedAt.Before(before)).To(BeFalse())
		return live, released
	}
	_, released := openAndRead()
	_, reopened := openAndRead()
	g.Expect(reopened.ReleasedAt.Equal(*released.ReleasedAt)).To(BeTrue(), "restart must not extend legacy revival window")
}
