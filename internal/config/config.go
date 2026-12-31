package config

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Config contains the validated settings of a gateway instance.
type Config struct {
	Domain, Suffix, Key, WorkerKey, Secret, Callback, Account, Token, Listen string
	Database                                                                 gorm.Dialector
}

var (
	domainLabel    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	suffixPattern  = regexp.MustCompile(`^[a-z0-9_-]*$`)
	accountPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// Load reads and validates the gateway settings from the supplied environment.
func Load(get func(string) string) (Config, error) {
	c := Config{
		Domain:    strings.ToLower(get("MAIL_DOMAIN")),
		Suffix:    strings.ToLower(get("MAIL_SUFFIX")),
		Key:       get("API_KEY"),
		WorkerKey: get("WORKER_KEY"),
		Secret:    get("WEBHOOK_SECRET"),
		Account:   get("CF_ACCOUNT_ID"),
		Token:     get("CF_API_TOKEN"),
		Listen:    get("LISTEN_ADDR"),
	}
	if c.Listen == "" {
		c.Listen = ":8080"
	}
	var err error
	c.Database, err = DatabaseDriver(get("DATABASE_URL"))
	if err != nil {
		return c, err
	}
	site, err := url.Parse(get("LOBEHUB_URL"))
	if err != nil || (site.Scheme != "https" && site.Scheme != "http") || site.Hostname() == "" || site.User != nil || site.RawQuery != "" || site.Fragment != "" {
		return c, errors.New("invalid LOBEHUB_URL: expected an HTTP or HTTPS site URL")
	}
	c.Callback = site.JoinPath("api/agent/accounts/webhooks/agent-mail").String()
	validDomain := strings.Contains(c.Domain, ".") && len(c.Domain) <= 253
	for _, label := range strings.Split(c.Domain, ".") {
		if !domainLabel.MatchString(label) {
			validDomain = false
			break
		}
	}
	keys := map[string]bool{c.Key: true, c.WorkerKey: true, c.Secret: true, c.Token: true}
	if !validDomain || len(c.Suffix) >= 64 || !ValidSuffix(c.Suffix) || !accountPattern.MatchString(c.Account) || keys[""] || len(keys) != 4 {
		return c, errors.New("invalid mail configuration: check domain, suffix, account and distinct secrets")
	}
	return c, nil
}

// DatabaseDriver selects the GORM driver for a configured database URL.
func DatabaseDriver(raw string) (gorm.Dialector, error) {
	if raw == "" {
		raw = "sqlite://mail.db"
	}
	if file, ok := strings.CutPrefix(raw, "sqlite://"); ok {
		if file == "" || strings.ContainsAny(file, "?#") {
			return nil, errors.New("expected a SQLite file path after sqlite://")
		}
		return gormlite.Open(file), nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || len(u.Path) < 2 {
		return nil, errors.New("DATABASE_URL must use sqlite://, postgres:// or postgresql://")
	}
	return postgres.Open(raw), nil
}

// ValidSuffix reports whether the suffix uses the mailbox suffix alphabet.
func ValidSuffix(s string) bool { return suffixPattern.MatchString(s) }
