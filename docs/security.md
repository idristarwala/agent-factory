# Security

Agent Factory assumes that models, evidence, and tool results can be wrong or hostile. They can influence a proposal. They cannot change permissions, checks, or where a change is sent.

## Authentication

- The server listens on `127.0.0.1:8765` unless you pass another `--addr`.
- API callers send `Authorization: Bearer <token>`. Browsers sign in with `POST /api/auth/login` and receive a session cookie that lasts 12 hours and is `HttpOnly` and `SameSite=Strict`. It is also `Secure` over TLS.
- Tokens and sessions are stored as SHA-256 hashes. Named tokens can be scoped, can expire, and can be revoked. A scoped token cannot create a broader one.
- `POST /api/auth/login` binds the session to the token's tenant and scopes. A session cannot gain authority the token did not have, and it stays in that token's tenant. An empty credential is refused.
- Named-token sign-in loads the actor and records last use in the token's tenant.
- The server ignores any `actor_id` a caller claims and uses the signed-in identity.
- Single sign-on through OIDC is optional. Groups must be mapped to roles explicitly, and an unmapped group never becomes `owner` or `policy`. Each login replaces the IdP-mapped roles. A revoked group loses that role. Authorities granted outside the IdP stay.

## Roles and permissions

| Role | Rank |
| --- | --- |
| `owner`, `policy` | 3 |
| `expert` | 2 |
| `clerk` | 1 |

A domain grants actions such as `decide`, `act`, and `policy` to roles. Every `/api` route is listed in one security table with its scopes and required role, and a route missing from that table returns `403`. A registered path called with an unlisted method returns `405`. Owner-scoped routes and policy-scoped routes require `owner` or `policy` authority, including for browser sessions and unscoped tokens, unless the handler already lets a caller manage their own tokens and sessions or checks that domain's `decide` or `policy` grant. `GET /api/actors` stays closed to anyone without that global authority.

These steps always need more than a normal role:

- Activating a rule (a `lesson` in the API) that failed its test needs `owner` or `policy` and a written reason.
- Granting a standing permission needs the action it covers. Only `owner` or `policy` can grant one for every action.
- Deleting personal data needs `owner` or `policy`.
- Approving an outside change needs `act` or `decide` in that domain, or a standing permission.
- Domains can require two people for high-risk changes. The second approval must come from a different person and session.

## Outside changes

A change moves through preview, authorize, execute, and settle.

- An authorization works once. It is void if the facts it relied on have changed.
- Only a proposed change can be authorized, and a sent change can never be authorized again.
- A change can be withdrawn until it is sent, also while it waits for a second approval.
- The intention to send is saved before anything is sent. After a crash or lost reply, the result is `unknown`, and the change is never resent blindly.
- Only the operator can register a target. The HTTP API cannot.
- If a target is missing, the send is refused and the approval stays unused.
- Practice mode records what would have been sent and never contacts the target.
- Targets can receive HMAC-SHA256 signatures and an `Idempotency-Key`.

## Tenants

SQLite and PostgreSQL isolate rows by tenant. The store tenant comes from the signed-in token or `AGENT_FACTORY_TENANT_ID`. A `tenant_id` written inside a JSON body cannot create, overwrite, or append another tenant's records, lesson usage, or events.

## Tools

- While proposing an answer, an agent can call only tools the operator marked read-only.
- The trust ladder sets each tool to `allowed`, `not_yet`, or `never`. A tool loses trust after a violation or a leaked secret.
- Secrets are masked in tool inputs before the tool runs.
- Tool results are scanned for prompt injection before they reach the model.
- Domains loaded over HTTP cannot start local MCP commands unless you allow the command by name. They also cannot carry inline MCP credentials.
- Domains loaded from disk by the operator can start local processes. Those stdio MCP children receive only a minimal OS allowlist (`PATH`, `HOME`, `TMPDIR`/`TEMP`, `LANG`, and on Windows `SystemRoot`) plus variables the server declares in `env`. A declared value may name a secret as `${secret:NAME}`. HTTP-loaded domains cannot set loader or interpreter-startup names in `env`. `inherit_env: true` is an explicit opt-in for a trusted local server and logs a warning. Load only folders you trust.
- MCP tools are approved on first connection, so check what a server offers with `agent-factory mcp tools` before you rely on it. A tool that changes afterwards is held until someone with owner or policy authority approves it. In an `autonomous` domain, a separate agent reviews it instead. It records its reason, and you can undo an approval with `agent-factory mcp undo`. Tools of action targets always wait for a person. Text from MCP servers is marked as data in prompts, with secrets and personal data masked.

## Network access

Add-ons, HTTP MCP servers, remote domains, image downloads, and HTTP action targets share one client that refuses loopback, private, link-local, and carrier-grade NAT addresses, including after a redirect. List exceptions in `AGENT_FACTORY_EGRESS_ALLOWLIST`. A public webhook with an `http://` address is refused unless its host is on that list. Credentials are dropped when a redirect leaves the original host. HTTP action targets refuse a redirect to another origin, so custom headers, HMAC signatures, and the change body are not forwarded.

An HTTP or MCP action target with no readback URL or state tool cannot confirm a delivery from its own cache. Cached send keys stay isolated per tenant and expire.

Files that HTTP callers load must be inside `AGENT_FACTORY_ALLOWED_ROOT`. When it is unset, callers must send content inline.

## Browser and webhook requests

- Signing out of the web app, or an expired session, clears everything the browser held for that person.
- Requests that change data are refused when they come from another site, unless its origin is in `AGENT_FACTORY_ALLOWED_ORIGINS`.
- Webhooks must carry an HMAC-SHA256 signature and, by default, a signed timestamp. A repeated idempotency key returns the first run. The trigger id selects the tenant before the webhook is accepted.
- `GET /metrics` requires operator authentication when credentials exist, and an owner-scoped token or full-authority session. The numbers cover the whole process, including every tenant.
- Sign-in, webhooks, and routes that call models are rate limited.

## Secrets

- Set `AGENT_FACTORY_MASTER_KEY` or `AGENT_FACTORY_KMS_KEY_ID` in production. Stored webhook, session, and connector secrets are then encrypted with AES-256-GCM. Rotate keys with `agent-factory db rotate-keys`, which also replaces the data key.
- Secrets are removed from logs, tool traces, and streamed output.
- A webhook secret set in a domain file is kept with the trigger. Domain records and API responses show only `has_secret`.
- Personal data such as emails, phones, SSNs, payment cards, names, addresses, and loyalty IDs is masked on discovery prompts, stored investigation runs, and retention archives. Secret redaction stays separate, so other agents still see the contact fields their work needs.
- Evidence marked secret is never sent to a model.
- Domains and add-ons that contain live secrets are refused at install.

## Images

Image evidence must be an `https://` URL on a public host, or an inline PNG, JPEG, WebP, or GIF. SVG, `file://`, and URLs with credentials are refused. Remote images are copied when the case opens, so a later change at the source has no effect.

## Signed packages

Add-ons and remote domains can be signed with Ed25519, RSA, or Sigstore. Set `AGENT_FACTORY_TRUSTED_KEYS`, and set `AGENT_FACTORY_REQUIRE_SIGNATURES` to refuse unsigned packages. Keyless Sigstore signatures are also checked against the issuer and identity you configure.

## Production checklist

- [ ] Put the server behind TLS, and list the proxy in `AGENT_FACTORY_TRUSTED_PROXIES`.
- [ ] Set a master key or KMS key.
- [ ] Give each person and service its own token, or use single sign-on.
- [ ] Set `AGENT_FACTORY_ALLOWED_ROOT` if HTTP callers load domains from disk.
- [ ] Keep `AGENT_FACTORY_EGRESS_ALLOWLIST` as short as possible.
- [ ] Try each new domain in practice mode first.
- [ ] Back up the database and test the restore.
