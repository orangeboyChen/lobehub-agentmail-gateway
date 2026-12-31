package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm/clause"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/config"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/mail"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

func fixture(t *testing.T) *gateway {
	t.Helper()
	cfg := map[string]string{"MAIL_DOMAIN": "Example.org", "API_KEY": "api", "WORKER_KEY": "worker", "WEBHOOK_SECRET": "secret", "LOBEHUB_URL": "https://app.example.org", "CF_ACCOUNT_ID": "abc", "CF_API_TOKEN": "fake", "DATABASE_URL": "sqlite://" + filepath.Join(t.TempDir(), "test.db")}
	c, err := config.Load(func(k string) string { return cfg[k] })
	g := NewWithT(t)
	g.Expect(err).NotTo(HaveOccurred())
	gw, err := open(c)
	g.Expect(err).NotTo(HaveOccurred())
	pool, _ := gw.db.DB()
	t.Cleanup(func() { pool.Close() })
	return gw
}

type harness struct {
	*gateway
	*WithT
}

func (h harness) call(method, path, body string, status int) string {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if strings.HasPrefix(path, "/incoming") {
		r.Header.Set("Authorization", "Bearer worker")
	} else {
		r.Header.Set("Authorization", "Bearer api")
	}
	w := httptest.NewRecorder()
	h.routes().ServeHTTP(w, r)
	h.Expect(w.Code).To(Equal(status), "%s %s: %s", method, path, w.Body.String())
	return w.Body.String()
}

const createBody = `{"clientId":"agent-ada","ownerId":"u1","endUserId":"user:u1","displayName":"Ada","username":"Ada"}`

func (h harness) box() store.Inbox {
	var b store.Inbox
	h.Expect(json.Unmarshal([]byte(h.call("POST", "/v1/inboxes", createBody, 200)), &b)).To(Succeed())
	return b
}
func TestReopenedAddressConflict(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	first := h.box()
	h.call("DELETE", "/v1/inboxes/"+first.ID, "", 204)
	reopened := h.box()
	otherClient := strings.Replace(createBody, "agent-ada", "another-client", 1)
	h.Expect(h.call("POST", "/v1/inboxes", otherClient, 409)).To(ContainSubstring("identifier_taken"))
	h.Expect(h.box().ID).To(Equal(reopened.ID))
}

func TestLifecycle(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	w := httptest.NewRecorder()
	h.routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/inboxes", nil))
	h.Expect(w.Code).To(Equal(401))
	h.call("GET", "/healthz", "", 204)
	b := h.box()
	h.Expect(b.Address).To(Equal("ada@example.org"))
	h.Expect(b.EndUserID).To(Equal("user:u1"))
	h.Expect(h.box().ID).To(Equal(b.ID))
	for _, body := range []string{"{}", strings.Replace(createBody, "Ada", "..bad", 2), strings.Replace(createBody, "Ada", strings.Repeat("a", 65), 2)} {
		h.call("POST", "/v1/inboxes", body, 422)
	}
	h.call("POST", "/v1/inboxes", strings.Replace(createBody, "u1", "other", 2), 409)
	h.call("POST", "/v1/inboxes", strings.Replace(createBody, "agent-ada", "other", 1), 409)
	h.call("DELETE", "/v1/inboxes/"+b.ID, "", 204)
	h.call("DELETE", "/v1/inboxes/"+b.ID, "", 404)
	h.call("POST", "/v1/inboxes", strings.Replace(createBody, "u1", "other", 2), 409)
	reopened := h.box()
	h.Expect(reopened.ID).NotTo(Equal(b.ID))
	h.call("DELETE", "/v1/inboxes/"+b.Address, "", 409)
	h.call("DELETE", "/v1/inboxes/"+reopened.ID, "", 204)
	h.Expect(h.call("POST", "/v1/inboxes", `{"ownerId":"u","clientId":"agt"}`, 200)).To(ContainSubstring(hash([]byte("agt"))[:12] + "@example.org"))
}

const raw = "From: Bob <bob@example.net>\r\nReply-To: answer@example.net\r\nSubject: Hello\r\nMessage-ID: <parent@example.net>\r\nIn-Reply-To: <root@example.net>\r\nContent-Type: multipart/mixed; boundary=x\r\n\r\n--x\r\nContent-Type: text/html\r\n\r\n<p>Hi</p><script>skip</script>\r\n--x\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename=a.bin\r\nContent-Transfer-Encoding: base64\r\n\r\nYWJj\r\n--x--\r\n"
const incoming = "/incoming?from=bob%40example.net&to=Ada%40example.org"

func TestInbound(t *testing.T) {
	testInbound(t, fixture(t))
}

func TestPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set TEST_POSTGRES_URL to an empty disposable PostgreSQL database")
	}
	g := NewWithT(t)
	c := fixture(t).Config
	driver, err := config.DatabaseDriver(dsn)
	g.Expect(err).NotTo(HaveOccurred())
	c.Database = driver
	gw, err := open(c)
	g.Expect(err).NotTo(HaveOccurred())
	pool, _ := gw.db.DB()
	defer pool.Close()
	g.Expect(gw.db.Dialector.Name()).To(Equal("postgres"))
	testInbound(t, gw)
	reopened, err := open(c)
	g.Expect(err).NotTo(HaveOccurred())
	second, _ := reopened.db.DB()
	defer second.Close()
	h := harness{reopened, g}
	h.box()
	h.call("POST", "/v1/inboxes", strings.Replace(createBody, "agent-ada", "new-client", 1), 409)
	testRevivalWindow(t, reopened)
}

//go:generate mockgen -destination=transport_mock_test.go -package=gateway net/http RoundTripper

func testInbound(t *testing.T, gw *gateway) {
	t.Helper()
	h := harness{gw, NewWithT(t)}
	h.call("POST", "/incoming", "", 404)
	h.call("POST", incoming, raw, 404)
	b := h.box()
	h.call("POST", incoming, "bad header\r\n", 422)
	for range 2 {
		h.call("POST", incoming, raw, 204)
	}
	var messages []store.Message
	h.Expect(h.db.Find(&messages).Error).To(Succeed())
	h.Expect(messages).To(HaveLen(1))
	path := "/v1/messages/" + messages[0].ID
	detail := h.call("GET", path, "", 200)
	h.Expect(detail).To(ContainSubstring(`"text":"Hi"`))
	h.Expect(detail).To(ContainSubstring(`"receivedAt"`))
	h.Expect(h.call("GET", path+"/raw", "", 200)).To(Equal(raw))
	h.Expect(h.call("GET", path+"/attachments/0", "", 200)).To(Equal("abc"))
	h.call("GET", path+"/attachments/1", "", 404)
	h.call("GET", "/v1/messages/missing", "", 404)
	var events []object
	transport := NewMockRoundTripper(gomock.NewController(t))
	h.client.Transport = transport
	transport.EXPECT().RoundTrip(gomock.Any()).Times(2).DoAndReturn(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		h.Expect(r.Method).To(Equal(http.MethodPost))
		h.Expect(r.URL.String()).To(Equal("https://app.example.org/api/agent/accounts/webhooks/agent-mail"))
		h.Expect(r.Header.Get("Content-Type")).To(Equal("application/json"))
		body, err := io.ReadAll(r.Body)
		h.Expect(err).NotTo(HaveOccurred())
		var event object
		h.Expect(json.Unmarshal(body, &event)).To(Succeed())
		header := r.Header.Get("X-AgentMail-Signature")
		stamp, err := strconv.ParseInt(strings.TrimPrefix(strings.Split(header, ",")[0], "t="), 10, 64)
		h.Expect(err).NotTo(HaveOccurred())
		h.Expect(header).To(Equal(signature("secret", stamp, body)))
		h.Expect(time.Unix(stamp, 0)).To(BeTemporally("~", time.Now(), 5*time.Minute))
		events = append(events, event)
		status := http.StatusOK
		if len(events) == 1 {
			status = http.StatusServiceUnavailable
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"outcome":"delivered","success":true}`))}, nil
	})
	h.deliver(t.Context())
	var job store.Delivery
	h.Expect(h.db.Take(&job).Error).To(Succeed())
	h.Expect(job.Attempts).To(Equal(1))
	h.Expect(h.db.Model(&job).Update("Next", time.Now().Add(-time.Second)).Error).To(Succeed())
	h.deliver(t.Context())
	h.Expect(events).To(HaveLen(2))
	h.Expect(events[0]).To(Equal(events[1]))
	h.Expect(events[0]["type"]).To(Equal("message.received"))
	h.Expect(events[0]["data"].(object)["message"].(object)["id"]).To(Equal(messages[0].ID))
	h.Expect(h.db.Take(&store.Delivery{}).Error).To(HaveOccurred())
	h.call("POST", incoming, strings.Replace(raw, "Hello", "Another", 1), 204)
	h.call("DELETE", "/v1/inboxes/"+b.ID, "", 204)
	h.deliver(t.Context())
	h.Expect(h.db.Take(&store.Delivery{}).Error).To(HaveOccurred())
	h.call("GET", path, "", 404)
}

func TestSend(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	mock := NewMockSender(gomock.NewController(t))
	h.sender = mock
	box := h.box()
	path := "/v1/inboxes/" + box.ID + "/messages"
	for _, body := range []string{"{}", `{"to":"x","text":"x"}`, `{"text":"hello","to":["invalid"]}`, `{"text":"x","to":["a","b"]}`} {
		h.call("POST", path, body, 422)
	}
	mock.EXPECT().Send(gomock.Any(), mail.Payload{From: box.Address, To: []string{"one@example.net"}, Subject: "Hi", Text: "Hi", HTML: "<p>Hi</p>"}).Return("<sent@cf>", "queued", nil)
	body := `{"subject":"Hi","to":["one@example.net"],"text":"Hi","html":"<p>Hi</p>"}`
	var sent original
	res := h.call("POST", path, body, 200)
	h.Expect(json.Unmarshal([]byte(res), &sent)).To(Succeed())
	h.Expect(sent.MessageID).To(Equal("<sent@cf>"))
	var data object
	json.Unmarshal([]byte(res), &data)
	out := "/v1/messages/" + data["id"].(string)
	h.call("GET", out+"/raw", "", 404)
	mock.EXPECT().Send(gomock.Any(), gomock.Any()).Return("", "", errors.New("timeout"))
	h.call("POST", out+"/reply", `{"text":"retry"}`, 502)
	h.call("POST", incoming, raw, 204)
	var msg store.Message
	h.Expect(h.db.Where(clause.Neq{Column: "fingerprint", Value: ""}).Take(&msg).Error).To(Succeed())
	mock.EXPECT().Send(gomock.Any(), mail.Payload{From: box.Address, To: []string{"answer@example.net"}, Subject: "Re: Hello", Text: "thanks", Headers: map[string]string{"In-Reply-To": "<parent@example.net>", "References": "<root@example.net> <parent@example.net>"}}).Return("<reply@cf>", "delivered", nil)
	h.call("POST", "/v1/messages/"+msg.ID+"/reply", `{"text":"thanks","to":["wrong@example.net"]}`, 200)
	h.call("POST", "/v1/messages/missing/reply", body, 404)
	h.call("DELETE", "/v1/inboxes/"+box.ID, "", 204)
	h.call("POST", path, body, 404)
}

func TestServer(t *testing.T) {
	g := NewWithT(t)
	_, err := config.Load(func(string) string { return "" })
	g.Expect(err).To(HaveOccurred())
	c := fixture(t).Config
	c.Database, err = config.DatabaseDriver("sqlite://:memory:")
	g.Expect(err).NotTo(HaveOccurred())
	c.Listen = "127.0.0.1:0"
	ctx, cancel := context.WithTimeout(t.Context(), 1200*time.Millisecond)
	defer cancel()
	g.Expect(Run(ctx, c)).To(Succeed())
	c.Listen = "invalid"
	g.Expect(Run(t.Context(), c)).To(HaveOccurred())
	c.Database, err = config.DatabaseDriver("sqlite://" + t.TempDir())
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(Run(t.Context(), c)).To(HaveOccurred())
}

func TestRecovery(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	h.box()
	h.call("POST", incoming, "From: a@example.net\r\nSubject: Hi\r\n\r\nhello", 204)
	reopened, err := open(h.Config)
	h.Expect(err).NotTo(HaveOccurred())
	pool, _ := reopened.db.DB()
	defer pool.Close()
	var job store.Delivery
	h.Expect(reopened.db.Take(&job).Error).To(Succeed())
	var m store.Message
	h.Expect(reopened.db.Take(&m).Error).To(Succeed())
	h.Expect(string(m.Detail)).To(ContainSubstring(`"text":"hello"`))
	var p mail.Payload
	reply(&p, m)
	h.Expect(p.To).To(Equal([]string{"a@example.net"}))
	h.Expect(p.Headers).To(BeNil())
	h.Expect(reopened.db.Model(&job).Update("Attempts", 19).Error).To(Succeed())
	reopened.Callback = "http://127.0.0.1:0"
	reopened.deliver(t.Context())
	h.Expect(reopened.db.Take(&job).Error).To(Succeed())
	h.Expect(job.Attempts).To(Equal(20))
	m.Detail, _ = json.Marshal(object{"subject": strings.Repeat("x", 520<<10)})
	h.Expect(len(eventBody(job, store.Inbox{}, m))).To(BeNumerically("<", 512<<10))
	h.Expect(h.db.Migrator().DropTable(&store.Inbox{})).To(Succeed())
	h.call("POST", "/v1/inboxes", createBody, 500)
	h.call("POST", incoming, raw, 500)
}

func TestSuffixChangeKeepsIssuedMailbox(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	h.Suffix = "-agent"
	first := h.box()
	h.Expect(first.Address).To(Equal("ada-agent@example.org"))
	oldRoute := strings.Replace(incoming, "to=Ada%40", "to=Ada-agent%40", 1)
	h.call("POST", oldRoute, raw, 204)
	var saved store.Message
	h.Expect(h.db.Take(&saved).Error).To(Succeed())

	// Reopen the same database with the new default, as on a restart.
	c := h.Config
	c.Suffix = ""
	reopened, err := open(c)
	h.Expect(err).NotTo(HaveOccurred())
	pool, _ := reopened.db.DB()
	defer pool.Close()
	h.gateway = reopened
	h.Expect(h.box()).To(Equal(first))
	h.Expect(h.call("GET", "/v1/messages/"+saved.ID+"/raw", "", 200)).To(Equal(raw))
	h.call("POST", oldRoute, raw, 204)
	h.call("POST", incoming, raw, 404)
	h.call("POST", "/v1/inboxes", strings.ReplaceAll(createBody, "u1", "other"), 409)
	h.call("POST", "/v1/inboxes", strings.ReplaceAll(createBody, "Ada", "Other"), 409)
	h.call("POST", "/v1/inboxes", strings.Replace(createBody, "agent-ada", "second", 1), 200)
	h.call("POST", incoming, raw, 204)
	h.Expect(h.box().ID).To(Equal(first.ID))
	var messages []store.Message
	h.Expect(h.db.Find(&messages).Error).To(Succeed())
	h.Expect(messages).To(HaveLen(2))
	h.call("DELETE", "/v1/inboxes/"+first.ID, "", 204)
	h.Suffix = "-agent"
	h.call("POST", "/v1/inboxes", strings.ReplaceAll(createBody, "u1", "other"), 409)
}

func TestSuffixChangeBeforeValidation(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	body := strings.ReplaceAll(createBody, "Ada", strings.Repeat("x", 64))
	initial := h.call("POST", "/v1/inboxes", body, 200)
	h.Suffix = "_team"
	h.Expect(h.call("POST", "/v1/inboxes", body, 200)).To(MatchJSON(initial))
	h.call("POST", "/v1/inboxes", strings.Replace(body, "agent-ada", "second", 1), 422)
	h.Suffix = "-agent"
	dotted := strings.ReplaceAll(strings.Replace(createBody, "agent-ada", "dot-client", 1), "Ada", "Ada.")
	old := h.call("POST", "/v1/inboxes", dotted, 200)
	h.Suffix = ""
	h.Expect(h.call("POST", "/v1/inboxes", dotted, 200)).To(MatchJSON(old))
}
