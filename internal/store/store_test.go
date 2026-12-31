package store

import (
	"path/filepath"
	"testing"

	"github.com/ncruces/go-sqlite3/gormlite"
	. "github.com/onsi/gomega"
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
