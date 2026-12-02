---
status: accepted
date: 2026-12-02
decision-makers: Renan Tarouco da Fonseca
---

# Remote MCP servers can declare MCP OAuth, and Solaria signs in per target

## Context and problem statement

Hosted MCP servers, such as an issue tracker's or a chat workspace's, sign users in with OAuth. Each person who connects gets their own tokens, and the server acts as that person. Solaria can't use these servers today:

- A remote takes only headers whose values come from secrets (ADR 0005).
- A Vault credential names a secret in the target's secret source (ADR 0016). On Managed Agents, an MCP credential becomes a static bearer token in a host vault.

A server that offers only OAuth has no static token to put in a secret. An adopter's agents on OpenBot use two such servers through the app's own sign-in. When those agents became a Solaria project, nothing could declare that these servers sign in, or give the agents tokens.

Authorization is part of the MCP specification for HTTP transports (2025-11-25). It's OAuth 2.1 with PKCE. The server points to its authorization server through protected resource metadata (RFC 9728), and tokens are bound to the server with resource indicators (RFC 8707). Every MCP host follows it, so by ADR 0023's principle Solaria can model it once for every provider.

Each kind of host gets tokens in its own way:

- **Managed Agents vaults** hold `mcp_oauth` credentials (beta `managed-agents-2026-04-01`). A credential has the server's URL, an access token and its expiry. It can also have a refresh token with the client ID, token endpoint, token endpoint auth, resource and scope, and then the host refreshes the access token on its own. A validate endpoint probes the credential and reports `valid`, `invalid` or `unknown`.
- **Launchers (`claude-agent-sdk`, `gitagent`)** send headers from the run's environment variables. Claude Code can sign in to an MCP server itself, but each `process` run gets a scratch HOME (ADR 0014), so no sign-in survives from one run to the next. A browser can't open in CI or in a container anyway.
- **OpenBot** signs in in its own app.

How does a project declare that a remote signs in with MCP OAuth? Who signs in? Where do the tokens live, and how does each host get them? No secret may enter the repository, state, digests, logs, plans or rendered files.

## Decision drivers

- No token in the repository, state, digests, logs, plan output or rendered files, the same as other secrets.
- Each person signs in with their own account. A shared target acts as whoever signed in for it, so that should be a deliberate choice.
- One sign-in path for every target that needs tokens. Don't add a second way to authenticate for each host.
- Follow the MCP authorization specification and don't add to it. Solaria declares, and the specification decides how sign-in works.
- Plans fail early when a run would have no way to authenticate.

## Considered options

- **Static tokens only.** Keep today's model. A person creates an API key or personal token where the server offers one, and stores it as a secret.
- **Leave sign-in to each host.** Solaria declares nothing, and each host signs in on its own.
- **Tokens in the target's secret source.** A person signs in once and puts the tokens in a dotenv file or CI secret.
- **A Solaria sign-in per target, kept in the OS keychain.** Solaria runs the MCP OAuth flow, stores each target's tokens in the OS keychain, and hands them to each host the way that host takes credentials.

## Decision outcome

Chosen option: "A Solaria sign-in per target, kept in the OS keychain". It's the only option that works for servers that offer only OAuth on every host Solaria supports today. It keeps tokens out of files. And it gives each target its own grant, which is what refresh-token rotation requires (see "One grant per target").

**The remote declares it.** An McpServer remote may set `oauth`. This is a Solaria field: `server.json` has no field for it, since MCP clients find authorization when the server returns 401.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: McpServer
metadata: {name: tracker}
spec:
  remotes:
    - type: streamable-http
      url: https://mcp.tracker.example/mcp
      oauth:
        scopes: [read, write]   # optional; otherwise those the server's metadata advertises
        clientId: solaria-cli   # optional; a client registered with the authorization server
```

- `oauth: {}` with no fields is enough for most servers.
- A remote with `oauth` can't also send an `Authorization` header. `validate` fails, naming both.
- Packages can't set it. A stdio server takes its credentials from variables, as before.
- The remote's `oauth` is part of the McpServer's definition. An agent's `resolvedDigest` changes when one of its servers starts or stops signing in, or changes its scopes or client ID. The field is omitted when empty, so existing digests don't change (ADR 0008).

**A Vault grants it.** A Vault credential takes either `secretRef`, as today, or `oauth: {}`, which grants the sign-in for an `mcpServer` target:

```yaml
kind: Vault
metadata: {name: tracker}
spec:
  credentials:
    - name: tracker
      oauth: {}
      for: {mcpServer: {ref: tracker}}
```

- `validate` checks that the server's remote declares `oauth`. Scoping follows ADR 0016: an agent with vaults reaches an OAuth server only through a credential that grants it. An agent without vaults gets every server's sign-in, with the same warning as for secrets.
- The digest covers the credential's name, its kind (`oauth`) and its target, never a token.

**Signing in.** `solaria mcp login <server> -t <target>` follows the MCP authorization specification:

1. It sends an unauthenticated request to the remote's URL.
2. From the 401, it reads the protected resource metadata, then the authorization server's metadata.
3. It picks a client ID, in this order:
   - the remote's `clientId`;
   - Solaria's client ID metadata document, when the authorization server supports one;
   - dynamic client registration.
4. It opens the browser for an authorization code grant with PKCE (S256), with `resource` set to the remote's URL, and receives the code on a loopback redirect (RFC 8252).
5. It stores the tokens in the OS keychain.

Solaria's client ID metadata document is a static file on solaria.sh. Its URL is the client ID, so it must never move. Without a browser, `login` prints the URL to open instead.

Sign-in has more commands:
- `solaria mcp logout <server> -t <target>` deletes the target's tokens.
- `solaria mcp status -t <target>` lists the OAuth servers the target's agents use, each with its sign-in: none, signed in (with when the access token expires and whether it can be refreshed), or handed to the host (see below). For host vaults, it also asks the host to validate the credential.

`status` itself doesn't change. It never contacts hosts or reads the keychain.

**The keychain.** There's one entry per target and server URL:
- service `solaria.sh/mcp-oauth`;
- account `<target> <server URL>`.

Each entry is a JSON document holding the access token, its expiry, the refresh token, the client ID, the token endpoint and its auth method, the issuer, the resource and the scopes. It uses the platform's store: Keychain on macOS, Credential Manager on Windows, Secret Service on Linux.
- Where there's no keychain, such as headless Linux or CI, `login` fails and says so.
- Token sets that are too long for one Credential Manager entry are split across entries.

Entries are keyed by the target's name and the server's URL, not by the project. A person who uses the same target name in two projects signs in once for both. That's usually what they want, and `logout` undoes it.

**One grant per target.** OAuth 2.1 requires public clients to use refresh tokens that are sender-constrained or rotated, so a refresh token works only once. Two holders of the same grant break each other's refreshes. So each target has its own grant, and a grant has exactly one holder:
- the keychain, for targets whose runs read the token on this machine;
- the host vault, once apply hands the grant over to it.

Sign in again to switch accounts or recover from a revoked grant.

**Launchers.** On `claude-agent-sdk` (`process` and `docker`) and `gitagent`, an OAuth remote becomes an `Authorization: Bearer` header. Its value comes from a variable named after the server, `SOLARIA_MCP_OAUTH_<SERVER>`:
- The invocation lists it in `env`, like any secret's name (ADR 0014).
- The `run` line sets it with `solaria mcp token <server> -t <target>`, so a person can run the line as it is.
- Programs that use `invocation` do the same.

`mcp token` prints a valid access token. When the stored token expires within five minutes, it refreshes first, writes the rotated refresh token back, and holds a lock so parallel runs don't spend the same refresh token twice. The launcher handles the variable like any other secret: only the run gets it, and the bundle never holds it.

The token is read when the run starts. A run that outlives the access token loses the server partway through: tool calls start to fail with 401. Servers usually issue access tokens for an hour or more. Rotating the token during a run needs a hook in the SDK's MCP client, which is a follow-up to investigate.

**Managed Agents.** A Vault credential with `oauth` becomes an `mcp_oauth` credential in the host vault. Apply sends:
- the remote's URL;
- the access token and its expiry;
- the refresh block: client ID, refresh token, token endpoint, `token_endpoint_auth: none`, resource and scope.

The host then refreshes on its own, and apply deletes the keychain entry, since the host now holds the grant. As with other vault values (ADR 0016), apply sends tokens only when the credential is created, when its target changes, or with `--rotate-secrets`.
- When apply needs tokens and the target has no sign-in in the keychain, plan fails. The error names the credential and says to run `solaria mcp login <server> -t <target>`.
- A plan that needs no tokens doesn't read the keychain, so CI can apply a target after one person has signed in and applied it once.
- When the host reports the credential `invalid`, for example because the grant was revoked, sign in again and apply with `--rotate-secrets`.

Both placements work this way, since the host, not the self-hosted worker, calls remote MCP servers.

**Who the target acts as.** A target acts as the account that signed in for it. On a person's own target, that's the person. A shared target should sign in with an account meant for it, such as a bot or service account. Docs and the `login` output say so, since a routine (ADR 0024) on a shared target otherwise acts as one teammate for everyone.

**CI.** CI has no browser and no keychain.
- A run in CI uses a server's static token through `secretRef` where the server offers one. An exported OAuth grant would break the first time either copy refreshes.
- Applying to Managed Agents from CI works as described above: one person signs in and applies the credential, and later applies don't need tokens.
- The device authorization grant (RFC 8628) isn't part of MCP authorization. Solaria can support it if the specification adopts it.

**Hosts with their own sign-in.** A provider whose host signs in to MCP servers itself, as OpenBot does in its app, may meet `oauth` that way instead. Its plan then says the sign-in happens in the host. A provider with no way to sign in or take tokens fails plan for an agent that uses an OAuth remote. It names the server and the provider. Of today's providers, `stub` is the only one with no way; the launchers and Managed Agents all have one.

**Deferred:**
- client secrets, for servers that accept only confidential clients;
- per-agent scopes narrower than the server's;
- rotating a launcher run's token mid-run.

### Consequences

- Good, because servers that offer only OAuth work on every provider, and no token reaches the repository, state, digests, plans or rendered files.
- Good, because Managed Agents refreshes its own tokens, so scheduled runs keep working without anyone signing in again.
- Good, because the specification decides how sign-in works, so new servers work without changes to Solaria.
- Bad, because Solaria depends on the OS keychain (and grows by a keychain library), and machines without one can't sign in.
- Bad, because a long launcher run can lose a server when its access token expires.
- Bad, because a shared target acts as one account. Choosing that account is the team's job, and Solaria can only remind them.
- Bad, because Solaria commits to keeping its client ID metadata document at the same URL on solaria.sh for good.

### Confirmation

- Validation tests cover:
  - `oauth` together with an `Authorization` header;
  - a credential that grants `oauth` for a server without it;
  - an agent with vaults that uses an OAuth server no credential grants.
- A login test runs the flow against a fake MCP server and authorization server (`httptest`) for each client ID path: configured, metadata document and dynamic registration. It checks the PKCE challenge, the `resource` parameter and the stored entry. The test uses an in-memory keychain.
- A `mcp token` test covers refresh before expiry, writing back the rotated refresh token, and two concurrent refreshes.
- Golden tests show the header from `SOLARIA_MCP_OAUTH_<SERVER>` in each launcher's rendered config and in the invocation, with no token in them.
- The managed-agents fake API test covers:
  - creating an `mcp_oauth` credential;
  - an unchanged plan that doesn't read the keychain;
  - `--rotate-secrets`;
  - a missing sign-in failing plan;
  - deleting the keychain entry after apply.
  It checks that no token reaches the transcript, state or plan output.

## Pros and cons of the options

### Static tokens only

- Good, because nothing changes.
- Bad, because servers that offer only OAuth can't be used at all, and keys that do exist are often broader than an OAuth grant.

### Leave sign-in to each host

- Good, because Solaria adds no sign-in of its own.
- Bad, because launcher runs can't keep a host's sign-in (each `process` run gets a scratch HOME, ADR 0014), and nothing can open a browser in CI or a container.
- Bad, because Managed Agents has no sign-in of its own: its vault takes tokens someone else obtained.

### Tokens in the target's secret source

- Good, because it reuses secret sources and works in CI.
- Bad, because rotated refresh tokens can't be written back to a dotenv file or CI secret, so the grant breaks at its first refresh.
- Bad, because tokens sit in files next to the project.

## More information

- [MCP authorization, 2025-11-25 specification](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization)
- RFC 9728 (protected resource metadata), RFC 8414 (authorization server metadata), RFC 8707 (resource indicators), RFC 7591 (dynamic client registration), RFC 8252 (native apps, loopback redirects), RFC 8628 (device authorization grant), OAuth 2.1 (refresh token rotation for public clients)
- [ADR 0005](0005-mcp-server-follows-server-json.md): the remote's shape, which this ADR extends.
- [ADR 0008](0008-agent-identity.md): digest inputs.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): the invocation and the scratch HOME.
- [ADR 0016](0016-vault-scoped-credentials.md): vault credentials, which gain the `oauth` kind.
- [ADR 0023](0023-provider-native-builtin-tools.md): shared concepts only where every host follows a standard.
- [ADR 0024](0024-routines.md): routines that run as a target's account.
- Accepted 2026-12-02, with its implementation. What it settled:
  - The remote whose `oauth` counts is the one every provider connects to: the first streamable-http remote, else the first SSE one.
  - The `run` command calls `solaria mcp token <server> -t <target> --url <url>`. With `--url`, `token` reads no configuration, since a run starts in its workspace, not the project. The invocation lists each token as `signIns` (`env`, `server`, `url`), and its variable in `env`.
  - The claude-agent-sdk launcher reads the token variables from the caller's environment even with a dotenv secret source, and fails before the run starts when one is missing.
  - On Managed Agents, a sign-in sent again (`--rotate-secrets`) replaces the credential instead of updating it, because the host can't change a credential's client ID, and dynamic registration gives each sign-in a new one. Apply refreshes an access token that's about to expire before sending it, since the host takes only one that's still valid. Plan's check runs after rotation is decided, through a hook vault providers may implement.
  - Keychain entries longer than 2000 bytes are split on every platform, not only Windows. The refresh lock is a file in the user's cache folder; one older than a minute counts as left over.
  - `solaria mcp status` asks the host through its validate endpoint, which may refresh the token as it probes.
  - Not run: a sign-in against a real authorization server, a real `mcp_oauth` credential on Managed Agents, and the keychain on Windows and Linux.
