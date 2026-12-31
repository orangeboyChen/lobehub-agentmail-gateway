package config

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

func TestGatewayURLs(t *testing.T) {
	g := NewWithT(t)
	env := map[string]string{
		"MAIL_DOMAIN": "example.org", "API_KEY": "api", "WORKER_KEY": "worker",
		"WEBHOOK_SECRET": "secret", "CF_ACCOUNT_ID": "abc", "CF_API_TOKEN": "fake",
		"LOBEHUB_URL":  "https://app.example.org/base/",
		"DATABASE_URL": "postgresql://db:5432/mail",
	}
	load := func() (Config, error) { return Load(func(k string) string { return env[k] }) }
	c, err := load()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(c.Callback).To(Equal("https://app.example.org/base/api/agent/accounts/webhooks/agent-mail"))
	g.Expect(c.Database.Name()).To(Equal("postgres"))
	env["LOBEHUB_URL"] = "http://lobehub:3210"
	g.Expect(c.Suffix).To(BeEmpty())
	env["MAIL_SUFFIX"] = ""
	c, err = load()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(c.Suffix).To(BeEmpty())
	env["MAIL_SUFFIX"] = "-Team"
	c, err = load()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(c.Suffix).To(Equal("-team"))
	env["MAIL_SUFFIX"] = "@bad"
	_, err = load()
	g.Expect(err).To(HaveOccurred())
	env["MAIL_SUFFIX"] = strings.Repeat("a", 49)
	c, err = load()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(c.Callback).To(Equal("http://lobehub:3210/api/agent/accounts/webhooks/agent-mail"))
	for _, bad := range []string{"ftp://example.org", "http://user@example.org", "http://example.org/#bad"} {
		env["LOBEHUB_URL"] = bad
		_, err = load()
		g.Expect(err).To(HaveOccurred())
	}
	env["LOBEHUB_URL"] = "https://app.example.org"
	env["MAIL_SUFFIX"] = strings.Repeat("a", 64)
	_, err = load()
	g.Expect(err).To(HaveOccurred())
	delete(env, "MAIL_SUFFIX")
	env["DATABASE_URL"] = "sqlite://"
	_, err = load()
	g.Expect(err).To(HaveOccurred())
	env["DATABASE_URL"] = "https://db/mail"
	_, err = load()
	g.Expect(err).To(HaveOccurred())
	delete(env, "DATABASE_URL")
	c, err = load()
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(c.Database.Name()).To(Equal("sqlite"))
	env["LOBEHUB_URL"] = "https://example.org/?bad"
	_, err = load()
	g.Expect(err).To(HaveOccurred())
	delete(env, "LOBEHUB_URL")
	_, err = load()
	g.Expect(err).To(HaveOccurred())
}
