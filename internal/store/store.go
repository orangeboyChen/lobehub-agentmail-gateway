package store

import (
	"errors"
	"strings"

	"gorm.io/gorm"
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
