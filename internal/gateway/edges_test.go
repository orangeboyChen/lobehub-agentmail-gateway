package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	"go.uber.org/mock/gomock"

	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/mail"
	"github.com/orangeboyChen/lobehub-agentmail-gateway/internal/store"
)

func TestPartialMail(t *testing.T) {
	for _, tc := range []struct{ name, source, text string }{
		{"broken attachment", strings.Replace(raw, "YWJj", "!!!", 1), "Hi"},
		{"unknown charset", "From: From <bob@example.net>\r\nContent-Type: text/plain; charset=x-custom\r\n\r\nhello", "hello"},
		{"unreadable body", "From: bob@example.net\r\nContent-Transfer-Encoding: base64\r\n\r\n!!!", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := harness{fixture(t), NewWithT(t)}
			h.box()
			h.call("POST", incoming, tc.source, 204)
			var m store.Message
			h.Expect(h.db.Take(&m).Error).To(Succeed())
			path := "/v1/messages/" + m.ID
			var fields object
			h.Expect(json.Unmarshal([]byte(h.call("GET", path, "", 200)), &fields)).To(Succeed())
			h.Expect(fields["error"]).To(Equal("partial_mime"))
			h.Expect(fields["text"]).To(Equal(tc.text))
			h.Expect(fields["attachments"]).To(BeEmpty())
			h.Expect(h.call("GET", path+"/raw?original=1", "", 200)).To(Equal(tc.source))
			source := h.call("GET", path+"/raw", "", 200)
			if tc.name == "broken attachment" {
				h.Expect(source).To(Equal(tc.source))
			} else {
				h.Expect(source).To(HavePrefix("X-Auto-Response-Suppress: All\r\n"))
			}
			h.Expect(h.db.Take(&store.Delivery{}).Error).To(Succeed())
		})
	}
}

func TestDrainAcknowledgements(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	h.box()
	transport := NewMockRoundTripper(gomock.NewController(t))
	h.client.Transport = transport
	for i, body := range []string{`<html>Sign in</html>`, `{"outcome":"delivered","success":false}`, `{}`, `{"outcome":"ignored","success":false}`, `{"outcome":"delivered","success":true}`} {
		h.call("POST", incoming, strings.Replace(raw, "Hello", strings.Repeat("x", i+1), 1), 204)
		transport.EXPECT().RoundTrip(gomock.Any()).Return(&http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil)
	}
	h.drain(t.Context())
	h.drain(t.Context())
	var jobs []store.Delivery
	h.Expect(h.db.Order("next").Find(&jobs).Error).To(Succeed())
	h.Expect(jobs).To(HaveLen(4))
	h.Expect(jobs[0].Ignored).To(BeTrue())
	for _, j := range jobs[1:] {
		h.Expect(j.Ignored).To(BeFalse())
		h.Expect(j.Attempts).To(Equal(1))
		h.Expect(j.Next).To(BeTemporally(">", time.Now()))
	}
}

func TestRecipientNormalization(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	mock := NewMockSender(gomock.NewController(t))
	h.sender = mock
	box := h.box()
	path := "/v1/inboxes/" + box.ID + "/messages"
	for _, tc := range []struct{ input, want string }{
		{"  a@example.org  ", "a@example.org"},
		{"Ada Example <ada+work@example.org>", "ada+work@example.org"},
		{`"a b"@example.org`, `"a b"@example.org`},
		{"a@example.org\r\nBcc: b@example.org", ""},
		{"a@example.org, b@example.net", ""},
	} {
		body, _ := json.Marshal(object{"to": []string{tc.input}, "text": "hello"})
		if tc.want == "" {
			h.call("POST", path, string(body), 422)
			continue
		}
		mock.EXPECT().Send(gomock.Any(), mail.Payload{From: box.Address, To: []string{tc.want}, Text: "hello"}).Return("<m@cf>", "queued", nil)
		result := h.call("POST", path, string(body), 200)
		var msg original
		h.Expect(json.Unmarshal([]byte(result), &msg)).To(Succeed())
		h.Expect(msg.To[0].Address).To(Equal(tc.want))
	}
}

func TestLocalPartBoundaries(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	for _, suffix := range []string{"", "-agent", "_bot"} {
		h.Suffix = suffix
		limit := 64 - len(suffix)
		for _, name := range []string{".ada", "a..b", strings.Repeat("x", limit+1), "ada.", strings.Repeat("x", limit)} {
			body, _ := json.Marshal(object{"username": name, "clientId": id("cli_"), "ownerId": "user"})
			if len(name) == limit || name == "ada." && suffix != "" {
				h.Expect(h.call("POST", "/v1/inboxes", string(body), 200)).To(ContainSubstring(name + suffix + "@example.org"))
			} else {
				h.call("POST", "/v1/inboxes", string(body), 422)
			}
		}
	}
}

func TestWebhookReceiptBoundaries(t *testing.T) {
	g := NewWithT(t)
	for _, invalid := range []string{"", `{"outcome":"ignored"}`, `{"success":true}`, `{"outcome":"ignored","success":true}`, `{"outcome":"delivered","success":true} trailing`, `{"outcome":"delivered","success":true}` + strings.Repeat(" ", 65536)} {
		g.Expect(acknowledgement(strings.NewReader(invalid))).To(BeEmpty())
	}
}

func TestCanceledDispatcher(t *testing.T) {
	h := harness{fixture(t), NewWithT(t)}
	h.box()
	h.call("POST", incoming, raw, 204)
	transport := NewMockRoundTripper(gomock.NewController(t))
	h.client.Transport = transport
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.drain(ctx)
	var pending store.Delivery
	h.Expect(h.db.Take(&pending).Error).To(Succeed())
	h.Expect(pending.Attempts).To(BeZero())
}
