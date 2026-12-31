package mail

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/onsi/gomega"
)

func TestTransport(t *testing.T) {
	g := NewWithT(t)
	for _, tc := range []struct{ response, status string }{
		{`{"success":true,"result":{"message_id":"<m>","delivered":["to"]}}`, "delivered"},
		{`{"success":true,"result":{"message_id":"<m>","queued":["to"]}}`, "queued"},
		{`{"success":true,"result":{"message_id":"<m>","suppressed_recipients":["to"]}}`, "failed"},
		{`{"success":false}`, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer fake" || r.Method != "POST" {
				w.WriteHeader(403)
				return
			}
			io.WriteString(w, tc.response)
		}))
		c := NewCloudflare(srv.Client(), srv.URL, "fake")
		_, status, err := c.Send(context.Background(), Payload{To: []string{"to"}})
		srv.Close()
		g.Expect(status).To(Equal(tc.status))
		g.Expect(err != nil).To(Equal(status == "failed" || status == ""))
		_, _, err = c.Send(t.Context(), Payload{})
		g.Expect(err).To(HaveOccurred())
	}
}
