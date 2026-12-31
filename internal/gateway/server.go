package gateway

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"gorm.io/gorm"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/config"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/mail"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

type gateway struct {
	config.Config
	db     *gorm.DB
	sender Sender
	client *http.Client
	now    func() time.Time
}

func open(c config.Config) (*gateway, error) {
	db, err := store.Open(c.Database)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &gateway{Config: c, db: db, sender: mail.NewCloudflare(client, "https://api.cloudflare.com/client/v4/accounts/"+c.Account+"/email/sending/send", c.Token), client: client, now: time.Now}, nil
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
		key := g.Key
		if r.URL.Path == "/incoming" {
			key = g.WorkerKey
		}
		if r.URL.Path != "/healthz" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
			fail(w, 401, "unauthorized")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		m.ServeHTTP(w, r)
	})
}

// Run starts the HTTP gateway and its inbound webhook dispatcher until ctx is canceled.
func Run(ctx context.Context, c config.Config) error {
	g, err := open(c)
	if err != nil {
		return err
	}
	db, _ := g.db.DB()
	defer db.Close()
	srv := &http.Server{Addr: c.Listen, Handler: g.routes(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 90 * time.Second, WriteTimeout: 120 * time.Second}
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
