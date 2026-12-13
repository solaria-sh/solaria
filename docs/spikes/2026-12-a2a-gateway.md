# Spike: a gateway in front of Docker Agent's A2A server

- **Date:** 2026-12-13
- **Question:** Can an off-the-shelf gateway handle how callers reach an agent's A2A endpoint (its address, its token and the address its card advertises), so that one Docker Agent can call another with a token, without changing Docker Agent and without Solaria code in the request path?
- **Pinned software:**
  - agentgateway `v1.8.1`, the official image `cr.agentgateway.dev/agentgateway` (`sha256:d6298255637ec9712b02287d7eb097dc419dd2093b0946567714b51838b9b695`);
  - Docker Agent `v1.163.0`, inside the code owner's image that the `docker-agent` provider built (ADR 0029).
- **Method:**
  - Containers started by hand with `docker run`, on a docker network of their own, next to a target's containers but not touching them.
  - The gateway joined the network under the alias `code-owner`, listening on port 8082. The code owner's server, `docker-agent serve a2a`, ran in the gateway's network namespace (`--network container:<gateway>`), listening on `127.0.0.1:9000` without a token.
  - Callers were `curl` and Docker Agent's own `a2a` toolset, both in other containers on the network.
  - Items marked UNVERIFIED come from agentgateway's docs and weren't run.

## Why

The [Docker Agent spike](2026-11-docker-agent.md) found that one Docker Agent can't call another that requires a token:

- `serve a2a --auth-token` applies the token to every request, the Agent Card included, and has no setting to leave the card public;
- the `a2a` toolset sends its configured headers on calls, but not when it fetches the card.

So the caller's card request gets a 401, and the caller gets no tool. Docker Agent's docs list this as a limitation, and no issue or pull request tracks a fix. Solaria can't depend on one. A2A itself expects the card to be public and the calls to carry the credentials, which is what a gateway can provide.

## Summary

| Need | Result | How |
|---|---|---|
| Serve the card without a token | ✓ | A route for `/.well-known/agent-card.json` with no authentication policy |
| Rewrite the card's address to the gateway | ✓ | The route's `a2a: {}` policy. The card said `http://code-owner:8082/invoke`, keeping Docker Agent's `/invoke` path and taking the host from the caller's request |
| Require the token on every other request | ✓ 401 without it, or with a wrong one | An `apiKey` policy in `strict` mode on a second route that matches everything else |
| Pass calls with the token to the agent | ✓ | A `GetTask` for an unknown task reached the code owner, which answered `TASK_NOT_FOUND` |
| Keep the token's value out of the gateway's config | ✓ | `key: "$GW_TOKEN"` in the config, with the value in the container's environment: the real token passed, the literal text `$GW_TOKEN` didn't |
| Keep the agent's own server unreachable except through the gateway | ✓ | It listens on loopback inside the gateway's network namespace. Docker Agent allows a loopback listener without a token |
| A Docker Agent caller discovers the agent | ✓ | `docker-agent debug toolsets` listed `code_owner_code_owner`, with no patch to Docker Agent |
| A Docker Agent caller with a wrong token is refused | ✓ | `A2A call failed: unexpected HTTP status: 401 Unauthorized` |
| A Docker Agent caller with the token gets an answer | not run yet | It runs the code owner's model; the calls above show the token reaching the agent |

## Findings

### The card

- agentgateway rewrites the address in the card's `supportedInterfaces` to its own, keeping the path. It takes the host from the request, so a caller that asked for `http://code-owner:8082` gets `http://code-owner:8082/invoke` back. Docker Agent's server advertises its own listening address, `127.0.0.1:9000` here, and has no setting to change it, so without the rewrite callers would send their calls to their own loopback.
- The card is public: anyone who reaches the gateway can read the agent's name, its description and its skills. That's what A2A expects, and it's what Docker Agent's client needs.
- agentgateway's docs say the rewrite needs an agent on A2A 0.3.0 or later. Docker Agent serves 1.0. UNVERIFIED for older agents.

### Authentication

- The `apiKey` policy reads the key from `Authorization: Bearer <key>` by default. In `strict` mode a request without a valid key gets `401 authentication failed`, and the agent never sees it.
- Policies attach to routes, so the card's route has none and every other route has the key. A path other than the card's, such as `/x`, also needs the key.
- The docs say the gateway removes the `Authorization` header after validating the key, so the agent never receives the token. UNVERIFIED: the agent's server had no token configured and accepted the call either way.
- The config can name the key as `$NAME`, expanded from the gateway's environment when it loads. The docs don't describe this, but it works in `v1.8.1`, and `keyHash` (a SHA-256 of the key) is the documented way to keep the key out of the file. A provider can render the config with the variable's name only, as Solaria's other rendered files do.
- The docs describe JWT validation, external authorization and HTTP authorization rules with CEL too. UNVERIFIED; bearer keys are enough for this question.

### The network

- With the agent's server on loopback in the gateway's namespace, the only way to reach it is through the gateway. The host machine, which can reach containers on a docker network directly, reaches the gateway and its 401, not the agent.
- Containers that share a namespace depend on the one that owns it: when the gateway's container is removed, the namespace goes with it, and the agent's container loses its network. A provider has to restart an endpoint whenever it recreates its gateway.
- Several endpoints can share one gateway: each listens on its own loopback port, and the gateway routes by the host the caller asked for. Each endpoint's name becomes one of the gateway's aliases on the network. UNVERIFIED: this spike ran one endpoint.

### Other observations

- On start, the gateway tries to write a generated session key into its config file and logs a warning when the file is mounted read-only. It runs normally anyway. A provider should mount the config read-only and expect the warning, or give the gateway a writable copy.
- The gateway's access log records each A2A call's method, task state and context ID, and its admin UI listens on `localhost:15000` inside the container. Neither was needed here.
- Docker Agent's `serve a2a` accepted `--listen 127.0.0.1:9000` without `--auth-token` or `--insecure-no-auth`: it only asks for one of them on other addresses.

## What it changed

- Proposes ADR 0033: a `Gateway` kind that owns how callers reach endpoints, with an agentgateway provider for the `docker` placement. It changes ADR 0028, whose `tokenSecret` becomes one of two ways to protect an endpoint, and ADR 0029, whose endpoints can run behind a gateway.
- Agents calling endpoints no longer wait on Docker Agent: a caller reaches an endpoint through its gateway, whose card is public and whose calls carry the token.
