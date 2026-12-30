package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type config struct {
	domain, suffix, key, workerKey, secret, callback, account, token, listen string
	database                                                                 gorm.Dialector
}

var (
	domainLabel    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	suffixPattern  = regexp.MustCompile(`^[a-z0-9_-]+$`)
	accountPattern = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

func settings(get func(string) string) (config, error) {
	c := config{
		domain:    strings.ToLower(get("MAIL_DOMAIN")),
		suffix:    strings.ToLower(get("MAIL_SUFFIX")),
		key:       get("API_KEY"),
		workerKey: get("WORKER_KEY"),
		secret:    get("WEBHOOK_SECRET"),
		account:   get("CF_ACCOUNT_ID"),
		token:     get("CF_API_TOKEN"),
		listen:    get("LISTEN_ADDR"),
	}
	if c.suffix == "" {
		c.suffix = "-agent"
	}
	if c.listen == "" {
		c.listen = ":8080"
	}
	var err error
	c.database, err = databaseDriver(get("DATABASE_URL"))
	if err != nil {
		return c, err
	}
	site, err := url.Parse(get("LOBEHUB_URL"))
	if err != nil || (site.Scheme != "https" && site.Scheme != "http") || site.Hostname() == "" || site.User != nil || site.RawQuery != "" || site.Fragment != "" {
		return c, errors.New("invalid LOBEHUB_URL: expected an HTTP or HTTPS site URL")
	}
	c.callback = site.JoinPath("api/agent/accounts/webhooks/agent-mail").String()
	validDomain := strings.Contains(c.domain, ".") && len(c.domain) <= 253
	for _, label := range strings.Split(c.domain, ".") {
		if !domainLabel.MatchString(label) {
			validDomain = false
			break
		}
	}
	keys := map[string]bool{c.key: true, c.workerKey: true, c.secret: true, c.token: true}
	if !validDomain || len(c.suffix) >= 64 || !suffixPattern.MatchString(c.suffix) || !accountPattern.MatchString(c.account) || keys[""] || len(keys) != 4 {
		return c, errors.New("invalid mail configuration: check domain, suffix, account and distinct secrets")
	}
	return c, nil
}

func databaseDriver(raw string) (gorm.Dialector, error) {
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

type gateway struct {
	config
	db     *gorm.DB
	sender Sender
	client *http.Client
}

func open(c config) (*gateway, error) {
	db, err := gorm.Open(c.database, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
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
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &gateway{c, db, cloudflare{client, "https://api.cloudflare.com/client/v4/accounts/" + c.account + "/email/sending/send", c.token}, client}, nil
}

func (g *gateway) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	m.HandleFunc("POST /v1/inboxes", g.create)
	m.HandleFunc("DELETE /v1/inboxes/{inbox}", g.release)
	m.HandleFunc("GET /v1/messages/{id}", g.read)
	m.HandleFunc("GET /v1/messages/{id}/raw", g.read)
	m.HandleFunc("GET /v1/messages/{id}/attachments/{index}", g.read)
	m.HandleFunc("POST /v1/inboxes/{inbox}/messages", g.send)
	m.HandleFunc("POST /v1/messages/{id}/reply", g.send)
	m.HandleFunc("POST /incoming", g.receive)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := g.key
		if r.URL.Path == "/incoming" {
			key = g.workerKey
		}
		if r.URL.Path != "/healthz" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
			fail(w, 401, "unauthorized")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		m.ServeHTTP(w, r)
	})
}

func run(ctx context.Context, c config) error {
	g, err := open(c)
	if err != nil {
		return err
	}
	db, _ := g.db.DB()
	defer db.Close()
	srv := &http.Server{Addr: c.listen, Handler: g.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 90 * time.Second, WriteTimeout: 120 * time.Second}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			shutdown, stop := context.WithTimeout(context.Background(), 35*time.Second)
			defer stop()
			return srv.Shutdown(shutdown)
		case <-ticker.C:
			g.drain(ctx)
		}
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, err := settings(os.Getenv)
	if err == nil {
		err = run(ctx, c)
	}
	if err != nil {
		log.Fatal(err)
	}
}
