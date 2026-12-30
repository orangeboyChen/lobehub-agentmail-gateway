# Catch-all Email Worker

Deploy [index.mjs](index.mjs) as the email handler for one catch-all rule on
the receiving domain. Existing explicit routes can take priority. Any unregistered
recipient reaching the Worker receives a permanent rejection.

Configure these bindings on the deployed Worker:

| Binding | Type | Purpose |
| --- | --- | --- |
| GATEWAY_URL | Variable | Gateway HTTPS origin, e.g. `https://gateway.example.org`. The Worker posts the original MIME stream to `/incoming` on this origin. |
| WORKER_KEY | Secret | Copy the gateway's inbound-only `WORKER_KEY`. The gateway checks this bearer token before accepting mail. |

The Worker only needs these two bindings. Keep the Cloudflare sending token,
management API key and webhook signing secret on the gateway.
