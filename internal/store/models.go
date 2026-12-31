package store

import (
	"time"
)

// Inbox records an address reservation and its active routing keys.
type Inbox struct {
	ID            string     `json:"id" gorm:"primaryKey"`
	Address       string     `json:"address" gorm:"index"`
	ClientID      string     `json:"clientId"`
	DisplayName   string     `json:"displayName"`
	EndUserID     string     `json:"endUserId"`
	CreatedAt     time.Time  `json:"createdAt"`
	Owner         string     `json:"-"`
	ActiveAddress *string    `json:"-" gorm:"uniqueIndex"`
	ActiveClient  *string    `json:"-" gorm:"uniqueIndex"`
	ReleasedAt    *time.Time `json:"-"`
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
