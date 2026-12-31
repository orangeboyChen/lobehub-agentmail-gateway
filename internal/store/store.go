package store

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// Open connects, configures the single dispatcher pool and migrates the existing schema.
func Open(dialector gorm.Dialector) (*gorm.DB, error) {
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
	if err != nil {
		return nil, err
	}
	pool, _ := db.DB()
	// Serialize writes for the single dispatcher and the inbox reservation checks.
	pool.SetMaxOpenConns(1)
	if err = pool.Ping(); err != nil {
		pool.Close()
		return nil, errors.New("cannot connect to database: check DATABASE_URL")
	}
	if err = db.AutoMigrate(&Inbox{}, &Message{}, &Delivery{}); err != nil {
		pool.Close()
		return nil, err
	}
	// Legacy releases predate the release timestamp. Give this unknown history a
	// conservative full revival window beginning at the first successful upgrade.
	// The predicate makes this backfill idempotent on all subsequent restarts.
	if err = db.Model(&Inbox{}).
		Where(clause.Eq{Column: "active_address", Value: nil}).
		Where(clause.Eq{Column: "released_at", Value: nil}).
		Update("ReleasedAt", time.Now().UTC().Truncate(time.Microsecond)).Error; err != nil {
		pool.Close()
		return nil, err
	}
	return db, nil
}

// Active retrieves an active inbox by its ID or address.
func Active(db *gorm.DB, key string) (Inbox, error) {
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
