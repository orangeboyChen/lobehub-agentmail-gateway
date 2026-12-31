package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

func TestRevivalWindow(t *testing.T) {
	testRevivalWindow(t, fixture(t))
}

func testRevivalWindow(t *testing.T, gw *gateway) {
	t.Helper()
	h := harness{gw, NewWithT(t)}
	// A fixed UTC instant with sub-day precision exercises the exact boundary on
	// both SQLite and PostgreSQL (which stores timestamps to microseconds).
	now := time.Date(2027, 1, 1, 14, 25, 31, 123456000, time.UTC)
	gw.now = func() time.Time { return now }
	defer func() { gw.now = time.Now }()
	body := `{"clientId":"revive-first","ownerId":"owner-revival","username":"revive-test"}`
	other := strings.ReplaceAll(body, "owner-revival", "another-owner")
	anotherAgent := strings.ReplaceAll(body, "revive-first", "revive-second")
	readBox := func(body string) store.Inbox {
		var box store.Inbox
		h.Expect(json.Unmarshal([]byte(h.call("POST", "/v1/inboxes", body, 200)), &box)).To(Succeed())
		return box
	}
	first := readBox(body)
	h.Expect(first.Address).To(Equal("revive-test@example.org"))
	h.Expect(first.ReleasedAt).To(BeNil())
	now = now.Add(31 * 24 * time.Hour)
	h.Expect(readBox(body).ID).To(Equal(first.ID), "an active inbox never expires")
	h.call("POST", "/v1/inboxes", other, 409)
	inbound := "/incoming?from=bob%40example.net&to=revive-test%40example.org"
	h.call("POST", inbound, raw, 204)
	var oldMail store.Message
	h.Expect(h.db.Take(&oldMail, store.Message{InboxID: first.ID}).Error).To(Succeed())
	// First issuance still supports release by address. The timestamp is not
	// exposed in the provider's JSON response, and a late retry cannot move it.
	h.call("DELETE", "/v1/inboxes/"+first.Address, "", 204)
	var released store.Inbox
	h.Expect(h.db.Take(&released, store.Inbox{ID: first.ID}).Error).To(Succeed())
	h.Expect(released.ReleasedAt).NotTo(BeNil())
	h.Expect(released.ReleasedAt.Equal(now)).To(BeTrue())
	now = now.Add(revivalWindow - time.Microsecond)
	h.call("DELETE", "/v1/inboxes/"+first.ID, "", 404)
	var afterRetry store.Inbox
	h.Expect(h.db.Take(&afterRetry, store.Inbox{ID: first.ID}).Error).To(Succeed())
	h.Expect(afterRetry.ReleasedAt.Equal(*released.ReleasedAt)).To(BeTrue(), "late release must not extend the window")
	h.call("POST", "/v1/inboxes", other, 409)
	h.call("POST", "/v1/inboxes", strings.ReplaceAll(other, "revive-first", "revive-other"), 409)
	second := readBox(anotherAgent)
	h.Expect(second.ID).NotTo(Equal(first.ID))
	h.Expect(second.Address).To(Equal(first.Address))
	h.Expect(readBox(anotherAgent).ID).To(Equal(second.ID))
	h.call("POST", "/v1/inboxes", body, 409)
	h.call("DELETE", "/v1/inboxes/"+first.ID, "", 404)
	h.Expect(h.call("DELETE", "/v1/inboxes/"+first.Address, "", 409)).To(ContainSubstring("ambiguous_inbox"))
	h.Expect(readBox(anotherAgent).ID).To(Equal(second.ID))
	h.call("GET", "/v1/messages/"+oldMail.ID, "", 404)
	h.call("GET", "/v1/messages/"+oldMail.ID+"/raw", "", 404)
	h.call("GET", "/v1/messages/"+oldMail.ID+"/attachments/0", "", 404)
	h.call("POST", "/v1/messages/"+oldMail.ID+"/reply", `{"text":"hello"}`, 404)
	h.call("POST", "/v1/inboxes/"+first.ID+"/messages", `{"to":["nobody@example.net"],"text":"hello"}`, 404)
	h.call("POST", inbound, raw, 204)
	var newMail store.Message
	h.Expect(h.db.Take(&newMail, store.Message{InboxID: second.ID}).Error).To(Succeed())
	h.Expect(newMail.ID).NotTo(Equal(oldMail.ID))
	h.call("GET", "/v1/messages/"+newMail.ID, "", 200)

	// Releasing the re-opened inbox starts its own 30-day revival window. The
	// expired first historical row does not shorten that newer window.
	h.call("DELETE", "/v1/inboxes/"+second.ID, "", 204)
	now = now.Add(revivalWindow - time.Microsecond)
	third := readBox(body)
	h.Expect(third.ID).NotTo(Equal(second.ID))
	h.call("DELETE", "/v1/inboxes/"+third.ID, "", 204)
	now = now.Add(revivalWindow)
	for _, b := range []string{body, anotherAgent, other} {
		h.Expect(h.call("POST", "/v1/inboxes", b, 409)).To(ContainSubstring("identifier_taken"))
	}
	now = now.Add(365 * 24 * time.Hour)
	h.call("POST", "/v1/inboxes", body, 409)
	h.call("POST", inbound, raw, 404)
	h.Expect(h.db.Take(&oldMail, store.Message{ID: oldMail.ID}).Error).To(Succeed())
	h.Expect(h.db.Take(&newMail, store.Message{ID: newMail.ID}).Error).To(Succeed())
}

func TestConcurrentRevival(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	first := h.box()
	h.call("DELETE", "/v1/inboxes/"+first.ID, "", 204)
	bodies := []string{createBody, strings.Replace(createBody, "agent-ada", "other-client", 1), strings.Replace(createBody, "u1", "other-owner", 2)}
	results := make(chan int, len(bodies))
	var wg sync.WaitGroup
	for _, body := range bodies {
		wg.Go(func() {
			r := httptest.NewRequest(http.MethodPost, "/v1/inboxes", strings.NewReader(body))
			r.Header.Set("Authorization", "Bearer api")
			w := httptest.NewRecorder()
			h.routes().ServeHTTP(w, r)
			results <- w.Code
		})
	}
	wg.Wait()
	close(results)
	codes := []int{}
	for code := range results {
		codes = append(codes, code)
	}
	h.Expect(codes).To(ConsistOf(200, 409, 409))
	var rows []store.Inbox
	h.Expect(h.db.Where(&store.Inbox{Address: first.Address}).Find(&rows).Error).To(Succeed())
	h.Expect(rows).To(HaveLen(2))
}
