# LobeHub Agent Mail Gateway

Give agents in your self-hosted [LobeHub](https://github.com/lobehub/lobehub) instance their own email addresses on a domain you control, using Cloudflare Email Routing and Email Sending.

The gateway implements LobeHub's native Agent Mail provider API. Agents can receive, read, send and reply to email directly from LobeHub, without a separate mail plugin or MCP server. A single Cloudflare Email Worker handles incoming messages for all agent mailboxes. The gateway stores mail and attachments in SQLite or PostgreSQL and delivers signed inbound events to LobeHub.

```mermaid
flowchart LR
    sender[External sender] --> routing[Cloudflare Email Routing]
    routing --> worker[Email Worker]
    worker --> gateway[Agent Mail Gateway]
    gateway -->|Signed inbound event| lobe[LobeHub]
    lobe -->|Read / manage / send| gateway
    gateway --> sending[Cloudflare Email Sending]
    sending --> recipient[Recipient]
    gateway --- db[(SQLite / PostgreSQL)]
```

## Quick start

### 1. Configure Cloudflare

Enable [Email Routing](https://developers.cloudflare.com/email-service/api/route-emails/) and [Email Sending](https://developers.cloudflare.com/email-service/api/send-emails/rest-api/) for your domain. Create an API token with Email Sending permission. Sending to arbitrary external recipients requires a supported paid plan.

### 2. Run the gateway

Clone this repository and copy the example environment file:

```sh
git clone https://github.com/orangeboyChen/lobehub-agentmail-gateway.git
cd lobehub-agentmail-gateway
cp .env.example .env
```

Edit `.env`:

- `MAIL_DOMAIN`: your receiving and sending domain (e.g. `example.org`).
- `LOBEHUB_URL`: your LobeHub server URL.
- `CF_ACCOUNT_ID`, `CF_API_TOKEN`: Cloudflare account ID and sending token.
- `API_KEY`, `WORKER_KEY`, `WEBHOOK_SECRET`: three distinct, randomly generated secrets (e.g. `openssl rand -hex 32` for each).
- Optional: `MAIL_SUFFIX=-agent` issues addresses such as `ada-agent@example.org`; otherwise they look like `ada@example.org`.

Run a single instance with Docker:

```sh
docker run -d --name agentmail-gateway \
  --restart unless-stopped --env-file .env \
  -v agentmail-data:/data -p 127.0.0.1:8080:8080 \
  ghcr.io/orangeboychen/lobehub-agentmail-gateway:latest
```

Expose the gateway through an HTTPS reverse proxy so the Email Worker and LobeHub can reach it. Keep the management API restricted to the LobeHub server. SQLite is stored on the persistent volume; to use PostgreSQL instead, set `DATABASE_URL` to your PostgreSQL connection URL.

You can also [download a Linux binary](https://github.com/orangeboyChen/lobehub-agentmail-gateway/releases) or build the image locally with `docker build -t agentmail-gateway .`.

### 3. Route incoming email

Deploy [the Email Worker](worker/index.mjs) and configure your domain's catch-all Email Routing rule to send mail to it. Set these Worker bindings:

| Binding | Value |
| --- | --- |
| `GATEWAY_URL` | Gateway HTTPS origin, e.g. `https://mail-gateway.example.org` |
| `WORKER_KEY` | The matching gateway secret (Worker secret binding) |

See the [Worker setup guide](worker/README.md) for details.

### 4. Connect LobeHub

On a self-hosted LobeHub version with native Agent Mail support, set:

```dotenv
AGENT_MAIL_API_BASE_URL=https://mail-gateway.example.org
AGENT_MAIL_API_KEY=<gateway API_KEY>
AGENT_MAIL_WEBHOOK_SECRET=<gateway WEBHOOK_SECRET>
# Optional: enable the QStash-backed agent runtime.
# AGENT_RUNTIME_MODE=queue
```

Use the gateway origin without `/v1`. Leave `AGENT_MAIL_WEBHOOK_URL` unset to use shared webhook signing; the gateway sends events to `LOBEHUB_URL/api/agent/accounts/webhooks/agent-mail`.

If QStash is configured in LobeHub, optionally enable `AGENT_RUNTIME_MODE=queue` to batch ordinary incoming mail into digests (60-minute windows by default). Configured wake senders and replies to existing agent mail threads can still wake the agent immediately. Leave this setting unset to use the local runtime, where mail eligible to wake an agent is processed without waiting for a digest.

Restart LobeHub, open an agent's **Mail** settings, and create a new mailbox with the desired address prefix. Send a message to the returned email address to test it. Existing mailboxes from a different provider are not automatically migrated. Released addresses can be reopened by their original owner within 30 days, after which they are permanently retired.

For advanced configuration, see [`.env.example`](.env.example) and the [API reference](docs/api.md).

## Development

Build the executable with `go build -o gateway ./cmd/gateway`, or run it with `go run ./cmd/gateway` after exporting the settings in `.env`. The Go entry point lives in `cmd/gateway`; `internal/config` handles environment settings, `internal/store` owns the GORM models and connection, `internal/mail` handles MIME parsing and Cloudflare sending, and `internal/gateway` implements HTTP routes and webhook delivery. The Cloudflare Worker is in `worker/`; release-only scripts are in `.github/scripts/`.

Run `go test -count=1 -race -coverpkg=./... ./...` for the Go tests and `node --test worker/index.test.mjs` for Worker tests. Set `TEST_POSTGRES_URL` to a disposable PostgreSQL database to exercise that backend. Run `go generate ./...` with GoMock v0.6.0 to regenerate test doubles and `golangci-lint run` with v2.12.2 to run the configured Go linters.

## License

[MIT](LICENSE).
