# LobeHub Agent Mail Gateway

Use LobeHub's native Agent Mail inbox with Cloudflare Email Routing and Email Sending.
A single catch-all Email Worker forwards raw messages to a Go process. The gateway issues
addresses such as `ada-agent@example.org`, stores messages in SQLite or PostgreSQL using GORM, and
signs inbound events for LobeHub. It only needs permission to send email through Cloudflare.

## Setup

1. Pick a domain where you control incoming email. Check existing MX records and
   explicit routes before configuring [Email Routing](https://developers.cloudflare.com/email-service/api/route-emails/).
   Onboard the same domain for [Email Sending](https://developers.cloudflare.com/email-service/api/send-emails/rest-api/).
   Sending to arbitrary external recipients requires a supported paid plan. Use a token
   scoped to Email Sending. The gateway never edits routing rules.
2. Run `cp -n .env.example .env` and edit the [gateway settings](.env.example).
   Generate independent random values for `API_KEY`, `WORKER_KEY` and `WEBHOOK_SECRET`.
   Supply them to the gateway via your secret manager along with the following settings.
   Use an HTTPS endpoint accessible to the Worker and restrict access to the management
   API to the LobeHub server. Keep the callback reachable from the gateway.
3. Run a single instance. For SQLite, mount a persistent private volume at `/data`
   writable by UID 65532. For PostgreSQL, set `DATABASE_URL` and omit the volume.
   Build with `docker build -t gateway .`, then run
   `docker run --env-file .env -v mail-data:/data -p 127.0.0.1:8080:8080 gateway`.
   Alternatively use `go build -o gateway .` with Go 1.26.2+ and run `./gateway` with
   the environment already exported.
4. Deploy [worker/index.mjs](worker/index.mjs) as an Email Worker. Set its
   `GATEWAY_URL` to the gateway HTTPS origin and its secret `WORKER_KEY` to the matching
   value. Configure one apex catch-all rule pointing at this Worker. Unknown addresses
   receive a permanent rejection, including unrelated addresses matched by this rule.
5. Configure the LobeHub server for shared webhook signing as described below, restart
   it and provision a fresh mailbox. The native UI in v2.3.13-canary.7 has a fixed
   domain hint. Enter only the prefix and use the actual address returned by the gateway.

| Gateway setting | Meaning |
| --- | --- |
| MAIL_DOMAIN | Required ASCII domain, e.g. example.org |
| MAIL_SUFFIX | Local-part suffix, defaults to `-agent` |
| API_KEY | Deployment-wide LobeHub API bearer secret |
| WORKER_KEY | Inbound-only Worker bearer secret |
| WEBHOOK_SECRET | Shared callback signing secret |
| LOBEHUB_URL | LobeHub HTTPS site URL, e.g. `https://lobehub.example.org` |
| WEBHOOK_URL | Optional full callback URL. Overrides LOBEHUB_URL. |
| CF_ACCOUNT_ID, CF_API_TOKEN | Cloudflare account ID and sending token |
| DATABASE_URL | PostgreSQL connection URL. Takes precedence over DB_PATH. |
| DB_PATH | SQLite file when DATABASE_URL is empty. Defaults to `mail.db` in the working directory. |
| LISTEN_ADDR | Default `:8080` |

### Which URL goes where?

- **Worker → gateway**: the Worker posts raw mail to `GATEWAY_URL/incoming`.
- **Gateway → LobeHub**: after storing the message, the gateway posts a signed event to
  `LOBEHUB_URL/api/agent/accounts/webhooks/agent-mail`. Set `WEBHOOK_URL` only if
  you need a different full endpoint. The event lets LobeHub fetch the message
  and apply its agent wake rules.
- **LobeHub → gateway**: the native provider uses `AGENT_MAIL_API_BASE_URL` for mailbox
  management, reading, sending and replying.

Set `AGENT_MAIL_API_BASE_URL` to the gateway origin **without** `/v1`.
Set `AGENT_MAIL_API_KEY` and `AGENT_MAIL_WEBHOOK_SECRET` to the matching gateway
values. Leave LobeHub's `AGENT_MAIL_WEBHOOK_URL` unset. The gateway owns the callback
target. Existing third-party inbox IDs and per-account secrets are not migrated.

## Operating model

### Storage

Keep `DATABASE_URL` empty for SQLite. For PostgreSQL, create a dedicated database
and give the gateway role permission to create and migrate tables in its schema.
Use a URL such as `postgresql://gateway:password@db:5432/agentmail?sslmode=verify-full`
with a trusted database certificate. URL-encode special characters in credentials.
A failed PostgreSQL connection stops startup. Switching drivers does not copy existing
mail or pending events. Back up your database before switching.

Run one gateway process per database. Both backends store raw MIME, attachment bytes inside
that MIME, message details and pending events. Protect the database and its backups as
private mail. Releasing an inbox stops routing but retains the data. Plan disk space
and retention separately. The gateway buffers messages in memory and dispatches one
pending event per second at most. Run it behind a proxy that limits concurrent uploads,
preserves raw bytes and supports the 25 MiB inbound limit. See [API and failure semantics](docs/api.md).

## Development and release

Run `go run golang.org/x/lint/golint@v0.0.0-20241112194109-818c5a804067 -set_exit_status ./...`,
`go mod tidy -diff`, `go vet ./...`, `go test -race -coverpkg=./... -covermode=atomic -coverprofile=coverage.out ./...`,
`node --test worker/index.test.mjs` and `python3 -B -m unittest discover -s scripts`.
To run the PostgreSQL integration test, point `TEST_POSTGRES_URL` at a fresh,
empty, disposable PostgreSQL database and run `go test -race -count=1 -run TestPostgres .`.
The test creates tables and leaves synthetic data in this database.

GoMock checks outbound requests and webhook retries. Gomega checks the HTTP contract and
database state on SQLite and PostgreSQL. Regenerate the GoMock test doubles with `go install go.uber.org/mock/mockgen@v0.6.0`
and `go generate ./...`. Tests use local servers, temporary databases and synthetic messages.

CI checks formatting, module consistency, golint, vet, tests, race detection, statement coverage
above 90%, and native Linux amd64 and arm64 image smoke tests. After merging, run
**Release** manually from the main branch. Choose patch, minor or major, or supply a
newer stable tag such as `v1.0.0`. The workflow checks the source, publishes both
architectures to GHCR under the version and `latest`, and creates a GitHub release
with Linux archives, SHA256SUMS and generated notes. GHCR package visibility is
managed separately from repository visibility.
