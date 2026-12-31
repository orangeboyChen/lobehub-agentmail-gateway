# Gateway API

This document covers the routes used by the LobeHub v2.3.13-canary.7
[mail provider](https://github.com/lobehub/lobehub/blob/v2.3.13-canary.7/apps/server/src/services/agentIdentity/providers/agentMail.ts).
The gateway uses a single trusted deployment and a fixed webhook target.
All examples are synthetic. All times are RFC 3339 unless explicitly marked as Unix seconds.

## Authentication and errors

Send `Authorization: Bearer <API_KEY>` on every /v1 request. The server key can
access every mailbox. Keep it server-side. Only the Worker uses `WORKER_KEY`.
`GET /healthz` is unauthenticated and returns 204 for a running process.

JSON errors use `{"error":{"code":"not_found","message":"not_found"}}`.
Expect 401 for invalid credentials, 404 for missing or released resources,
409 for reservations, 422 for invalid input, 500 for storage errors and 502 for
a rejected or indeterminate outbound request. Send UTF-8 JSON unless specified.

## Mailboxes

### POST /v1/inboxes

```json
{
  "clientId": "agt_demo-ada",
  "ownerId": "owner",
  "endUserId": "user:owner",
  "username": "ada",
  "displayName": "Ada"
}
```

Require clientId and ownerId. The other fields are optional. A missing username
uses the first 12 hex digits of SHA-256(clientId). The gateway lowercases the prefix. An omitted or empty
`MAIL_SUFFIX` adds nothing. For example, configuring `-agent` explicitly issues
`ada-agent@example.org` instead of `ada@example.org`.
The combined local part allows ASCII letters, digits, hyphens, underscores and
internal dots, with no consecutive dots and a maximum of 64 bytes. A prefix
ending in a dot is valid when the suffix makes it an internal dot. The domain and suffix only affect newly allocated addresses.
The active clientId is the idempotency key. After checking the owner, a retry
returns the original mailbox before validating a new candidate address. This
also applies to generated prefixes and addresses that would now exceed 64 bytes.
Use a different clientId for a different mailbox. Another owner cannot claim
the clientId or the original address (409).

A successful request returns 200 with an unwrapped object:

```json
{
  "id": "inb_EXAMPLE", "clientId": "agt_demo-ada", "address": "ada@example.org",
  "displayName": "Ada", "endUserId": "user:owner", "metadata": {},
  "createdAt": "2026-01-01T12:00:00Z"
}
```

### DELETE /v1/inboxes/{idOrAddress}

Returns 204 on release and 404 when already gone. The original owner can reopen
an address with the same prefix (and issued domain/suffix) before 30 days (720
hours) have elapsed since its latest release. A different owner cannot take the
address, even after this window. At exactly 30 days, the address is permanently
retired for everyone. An expired or otherwise reserved address returns 409
`identifier_taken`. Active addresses never expire. Reopening within the window
allocates a new inbox ID; old messages and old inbox IDs remain inaccessible,
and a re-release starts a new 30-day window.

Use the opaque inbox ID for release. For backward compatibility an address may
release its first issuance, but after reopening the address is ambiguous and
returns 409 `ambiguous_inbox` to prevent a delayed address-based delete from
releasing the new mailbox. A retry with an old opaque ID returns 404 without
altering the new mailbox or the release time. No routing rule is changed.

On upgrade from a version that did not record release times, already released
rows with an unknown release timestamp receive a one-time 30-day revival window
starting at their first successful migration. Active mailboxes, owner bindings,
and stored messages are unchanged. Restarting does not extend the window.

## Messages

| Method | Path | Behavior |
| --- | --- | --- |
| GET | /v1/messages/{id} | 200 JSON detail for an active inbox |
| GET | /v1/messages/{id}/raw | Original inbound message/rfc822 bytes. Outbound returns 404. |
| GET | /v1/messages/{id}/attachments/{index} | Decoded binary, zero-based MIME attachment index |
| POST | /v1/inboxes/{id}/messages | Send one message from the active inbox |
| POST | /v1/messages/{id}/reply | Resolve the original inbox and recipient on the server |

A send request takes `{"to":["person@example.net"],"subject":"Hello","text":"Hi","html":"<p>Hi</p>"}`.
Supply one recipient and at least one body. Surrounding spaces and a display
name are accepted. The gateway sends the normalized mailbox address, retaining
required local-part quotes. Multiple recipients and line breaks are rejected. A reply takes
`{"text":"Thanks","html":"<p>Thanks</p>"}`. The first Reply-To takes precedence over
From for inbound messages. Replying to an outbound message keeps its recipient.
The gateway adds Re: when needed and derives In-Reply-To and References from the parent.

Both operations return the stored message detail with HTTP 200 on delivery or queueing.
The internal id identifies a gateway record. messageId is the RFC Message-ID returned
by Cloudflare or read from the incoming headers. A 502 or connection timeout may
leave delivery uncertain. Inspect the Cloudflare activity log before resubmitting.
The gateway never retries an outbound send automatically. Each new POST is a new
operation. Queued status is a snapshot. Subsequent delivery events are not tracked.

Example detail with the HTML and text parts omitted from the webhook summary:

```json
{
  "id":"msg_EXAMPLE","inboxId":"inb_EXAMPLE","direction":"inbound",
  "status":"received","receivedAt":"2026-01-01T12:00:01Z","read":false,
  "from":{"address":"person@example.net","name":"Example"},
  "to":[{"address":"ada@example.org"}],"subject":"Hello",
  "attachments":[{"index":0,"filename":"note.txt","contentType":"text/plain","size":3}],
  "codes":[],"links":[],"snippet":null,
  "bcc":[],"cc":[],"replyTo":[],"error":null,
  "envelope":{"from":"person@example.net","to":"ada@example.org"},
  "messageId":"<m@example.net>","inReplyTo":"","references":[],
  "size":500,"text":"Hello","html":"<p>Hello</p>"
}
```

The gateway derives plain text for HTML-only mail. Code and link extraction, outbound
attachments, polling, webhook registration and mailbox listing are outside this subset.

## Worker ingestion

`POST /incoming?to=ada%40example.org&from=person%40example.net` requires
`Authorization: Bearer <WORKER_KEY>` and the original binary MIME stream.
Use the SMTP envelope address even for Bcc. The gateway accepts at most 25 MiB.
It commits a message and its pending delivery together before returning 204.
An identical raw message from the same envelope sender to the same mailbox
within 24 hours also returns 204 without a second event. The Worker rejects
404, 413 and 422 permanently. It propagates transient failures to Email Routing.
Use HTTPS and avoid logging envelope query parameters.

A malformed top-level header can still cause 422. A failed MIME part sets
`error` to `partial_mime` and preserves readable parts and the source. Only decoded
attachments receive indices. If the body is unreliable, the gateway sets
`suppressWake` and prepends `X-Auto-Response-Suppress: All` to the default
`/raw` response for LobeHub's loop guard. Use `/raw?original=1` for the exact
bytes. A broken attachment alone leaves a readable body eligible for normal wake rules.

## Callback to LobeHub

Use HTTPS for LobeHub or HTTP on a trusted internal network.
The gateway sends a signed JSON POST to the LobeHub server after storing inbound mail.
For `LOBEHUB_URL=https://app.example.org`, the destination is
`https://app.example.org/api/agent/accounts/webhooks/agent-mail`.
The X-AgentMail-Signature header is `t=<unix seconds>,v1=<hex>`.
Compute the lowercase HMAC-SHA256 over the decimal timestamp, a literal dot and
the exact request body with WEBHOOK_SECRET. Keep clocks within five minutes.

```json
{
  "id":"evt_EXAMPLE","createdAt":"2026-01-01T12:00:01Z","type":"message.received",
  "data":{
    "inbox":{"id":"inb_EXAMPLE","clientId":"agt_demo-ada","address":"ada@example.org"},
    "message":{"id":"msg_EXAMPLE","inboxId":"inb_EXAMPLE"}
  }
}
```

Normally data.message contains the summary fields through snippet in the example
detail. The compact form above is used for oversized summaries. LobeHub fetches
the detail and raw source after verification. A 2xx response must carry the LobeHub JSON acknowledgement.
`{"outcome":"delivered","success":true}` completes delivery even if wake rules
suppress the agent. `{"outcome":"ignored","success":false}` retains the receipt
with the ignored flag set and stops retries. LobeHub may report a duplicate this way.
Unknown 2xx responses, other HTTP statuses and transport failures trigger
persistent exponential retries from 2 to 1024 seconds. Each retry reuses the
event ID with a fresh signature. Pending events for released inboxes are discarded.
A single dispatcher drains due events in order and polls again after one second
when idle. The gateway retries failed notifications after restart. It cannot guarantee exactly
one agent run across network or application failures.
