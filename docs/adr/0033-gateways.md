---
status: proposed
date: 2026-12-13
decision-makers: Renan Tarouco da Fonseca
---

# A Gateway handles how callers reach an agent's endpoints

## Context and problem statement

An `Endpoint` (ADR 0028) lets other systems send an agent work over A2A. The runtime serves it, and the runtime enforces its token. On `docker-agent` (ADR 0029) that means `serve a2a --auth-token`, which applies the token to every request, the Agent Card included.

Agents calling each other is the next step, and it breaks on that point. Docker Agent's A2A client sends its configured headers on calls but not when it fetches the card, so a Docker Agent caller can't discover a Docker Agent endpoint that requires a token. Docker Agent's docs list this as a limitation, and nothing tracks a fix. Solaria can't wait on one, and it can't patch the runtime or slip its own proxy into it: Solaria applies only what a declared provider supports (ADR 0006).

A2A itself expects the card to be public and the calls to carry the credentials. Off-the-shelf gateways do this. The [gateway spike](../spikes/2026-12-a2a-gateway.md) put agentgateway in front of a Docker Agent server and found that a released, unpatched Docker Agent can then call it with a token.

How should a definition say that callers reach an endpoint through a gateway, and who deploys it?

## Decision drivers

- Agents call each other over A2A with a token, whatever runtimes they use, without waiting on any runtime to change.
- Every capability comes from a declared provider that plan checks (ADR 0006). Solaria adds no code of its own to a runtime or to the request path.
- How callers reach an agent isn't part of what the agent is: the agent's digests don't change (ADR 0008).
- Secrets never reach state, digests, logs, plan output or rendered files.
- Room for later gateways that do more, such as serving agents whose runtime has no A2A server, without changing the kinds.

## Considered options

- A `Gateway` kind that endpoints reference, deployed by a gateway provider.
- An `auth` field on the Endpoint, describing how callers authenticate.
- Endpoints without a token, on a network namespace only the target's agents share.
- A fix in Docker Agent's client, contributed upstream.
- A proxy that the `docker-agent` provider adds in front of each endpoint.
- A `Gateway` kind that an extension defines (ADR 0032).

## Decision outcome

Chosen option: "A `Gateway` kind that endpoints reference, deployed by a gateway provider", because it puts the part of serving that a runtime gets wrong, the address, the token and the card's address, in a component of its own, which a provider deploys and plan checks, and it works with runtimes as they are.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Gateway
metadata:
  name: appsec
spec:
  description: How the security agents reach each other
  protocol: a2a
  auth:
    scheme: bearer
    tokenSecret: APPSEC_A2A_TOKEN
---
apiVersion: solaria.sh/v1alpha1
kind: Endpoint
metadata:
  name: code-owner
spec:
  agent: {ref: code-owner}
  protocol: a2a
  gateway: {ref: appsec}
---
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata:
  name: local
spec:
  provider: docker-agent
  placement: docker
  gatewayProvider: agentgateway
  endpoints: [{ref: code-owner}]
```

### The kind

A `Gateway` names a `protocol` and how callers authenticate (`auth`). A `description` is optional.

- **Protocol.** `a2a` is the only value in this ADR, the same as for endpoints.
- **Authentication.** `auth.scheme: bearer` with `auth.tokenSecret`, a secret in the target's secret source that callers present as a bearer token. The gateway requires it on every request except the Agent Card, which stays public so callers can discover the agent. Later ADRs can add schemes, such as JWT or mutual TLS.
- **Host options** go under `spec.providers.<name>`, as an Agent's, a Routine's and an Endpoint's do (ADR 0004).

### Endpoints reference a gateway

- An Endpoint gets an optional `gateway: {ref}`. It takes exactly one of `gateway` and `tokenSecret`:
  - with `tokenSecret`, the runtime serves the endpoint and enforces the token itself, as in ADR 0028;
  - with `gateway`, the gateway serves the endpoint's address, card and token, and the runtime serves only the gateway.
- A gateway is served in a target when the target serves at least one endpoint that references it, as an McpServer is used where an agent references it. Targets don't list gateways.
- Several endpoints can share one gateway, and so one token. An endpoint that needs a token of its own references a gateway of its own.

### Targets choose the gateway provider

- `Target.spec.gatewayProvider` names the provider that deploys the target's gateways, on the target's placement. A target that serves an endpoint behind a gateway, without a gateway provider, fails plan.
- Gateway providers implement a `provider.GatewayHost` interface, and declare for each placement the protocols and auth schemes they serve. A gateway whose protocol or scheme the target's gateway provider doesn't serve fails plan, naming the gateway and the provider.
- Endpoint providers declare, for each placement, whether their runtime can serve an endpoint behind a gateway. An endpoint behind a gateway on a provider that can't fails plan, naming the endpoint and the provider.
- The first gateway provider is `agentgateway`, on the `docker` placement. It forwards A2A to a runtime that serves A2A itself, so the endpoint's provider must serve `a2a` (ADR 0028). Later gateway providers may serve agents whose runtime has no A2A server, as protocol adapters; that needs its own ADR, and the kinds don't change.
- Gateway providers can also be extensions (ADR 0032, proposed in [solaria-sh/solaria#89](https://github.com/solaria-sh/solaria/pull/89)), which host core kinds where a target's provider can't. The kind stays in the core, because the core uses it: validate checks an endpoint's `gateway`, the engine orders gateways before their endpoints, endpoint providers start their servers in the gateway's network namespace, and calling agents reach endpoints through it. How a gateway is deployed is what a provider, compiled in or an extension, supplies. So `agentgateway` is compiled in for now, and a gateway for Kong or Envoy, say, could later come as an extension, with no change to Solaria's core.

### What apply does on the `docker` placement

For each gateway a target serves, the `agentgateway` provider:

1. **Starts the gateway.** One container per gateway, `solaria-<target>.gateway-<gateway>`, from agentgateway's official image pinned by digest, with a restart policy, on the target's network `solaria-<target>` (ADR 0028). It has one network alias per endpoint behind it, the endpoint's name, and listens on port 8082.
2. **Renders its config.** One route per endpoint, chosen by the host the caller asked for: the card's path with no authentication and agentgateway's A2A policy, which rewrites the card's address to the gateway's, and every other path with a bearer key. The key appears in the config as the secret's name (`$APPSEC_A2A_TOKEN`), and its value reaches the container through docker's environment, as an endpoint's token does today. The config is mounted read-only.
3. **Gives each endpoint a loopback port.** The endpoint's provider starts the endpoint's container in the gateway's network namespace (`--network container:<gateway>`), where its runtime listens on `127.0.0.1:<port>` without a token. On `docker-agent` that's `serve a2a --listen 127.0.0.1:<port>`, which Docker Agent allows without `--auth-token`. The gateway provider assigns the ports, and state records them.

Callers on the target's network reach `http://<endpoint>:8082`, as they do now. The host machine, which can reach containers on a docker network directly, reaches the gateway, which requires the token. Nothing reaches the runtime's own server except the gateway.

### Digest, state and lifecycle

- **Digest.** A gateway has its own digest, over its protocol, its auth scheme, the name of its token secret and its provider fields for the target's gateway provider. Its description isn't in it. An endpoint's digest gains the name of its gateway, not the gateway's digest. Neither is in any agent's digests. The lock file pins gateways per target, as it pins endpoints.
- **State.** A Gateway is host-backed (ADR 0004): it gets a `gateways` entry in the target's state, with its host ID, its digest and the ports it gave its endpoints.
- **Order.** The engine creates and updates a gateway before the endpoints behind it, and deletes it after them.
- **Following the gateway.** Removing a container removes the network namespace its endpoints share, so whenever apply recreates a gateway, it restarts every endpoint behind it, and plan says why. Changing only the gateway's config, such as adding an endpoint, reloads it without recreating it, where the gateway provider can.
- **Refresh.** One that's missing, stopped or running another image is drift, and the next apply starts it and its endpoints again.

### Status

`solaria status` lists gateways next to endpoints, with their address on the target's network, the name of their token secret and the endpoints behind them. An endpoint behind a gateway shows the gateway's address and token secret.

### What Solaria doesn't do

- **It isn't in the request path.** The gateway is: a component a provider deploys, from its own official image, configured by a file Solaria renders, the way a runtime is. Solaria isn't running when callers reach it.
- **It adds nothing to the runtime.** The runtime serves A2A with its own server, on loopback.
- **It doesn't make agents call each other.** That needs an agent to declare the endpoints it calls, which is the next ADR. This one makes it possible on `docker-agent`: a Docker Agent caller reads the gateway's public card and sends the token on its calls.

### Changes to other ADRs

When this ADR is accepted:

- **ADR 0028.** `tokenSecret` becomes one of two ways to protect an endpoint, with `gateway` the other, and validate requires exactly one. "Solaria is never between a caller and the agent" stays; the ADR adds that a gateway, which a provider deploys, may be. The promise that the runtime "requires the token from callers" applies only to endpoints without a gateway.
- **ADR 0029.** `docker-agent` serves endpoints behind a gateway: in the gateway's network namespace, on a loopback port, without `--auth-token`.
- **ADR 0006** lists gateway providers next to agent providers.
- **ADR 0008** gets the gateway's digest, and the endpoint digest's new field, which is omitted when empty, so existing endpoint digests don't change.

### Consequences

- Good, because agents on `docker-agent` can call each other with a token, using Docker Agent as it is.
- Good, because the token, the card's address and who can reach an agent stop depending on each runtime getting them right.
- Good, because every piece is declared and checked: a target that can't deploy a gateway fails plan instead of serving an endpoint callers can't use.
- Good, because the agent's own server is no longer reachable from the host, only the gateway is.
- Good, because outside callers and agents use the same front door, where later concerns, such as logs, rate limits and token rotation, have one home.
- Bad, because there's one more kind, one more provider to build, and one more container per target.
- Bad, because cards are public to anyone who reaches the gateway: the agent's name, description and skills, but not what it does with a message.
- Bad, because endpoints behind a gateway share its token. A caller that has it can call every endpoint behind that gateway.
- Bad, because endpoints depend on their gateway's container: recreating it restarts them.
- Bad, because the gateway's support for `$NAME` in its config isn't documented. If it goes away, the provider falls back to `keyHash`, a SHA-256 of the key, which keeps the value out of the file but is derived from it.

### Confirmation

- `validate` tests: a gateway with an unknown protocol or scheme, an endpoint with both `gateway` and `tokenSecret` or neither, an endpoint referencing a missing gateway.
- A testscript shows plan failing for a target with an endpoint behind a gateway and no `gatewayProvider`, and for an endpoint provider that can't serve behind a gateway.
- Engine tests with fake providers: the gateway created before its endpoints and deleted after, endpoints restarted when the gateway is recreated, and drift when the gateway stops.
- Golden tests of the `agentgateway` provider's rendered config: the card's route without authentication, the bearer key as the secret's name, one route per endpoint.
- An opt-in integration test (`SOLARIA_IT_GATEWAY=1`): a Docker Agent caller discovers an endpoint through the gateway, is refused with a wrong token, and gets an answer with the right one.

## Pros and cons of the options

### A `Gateway` kind, deployed by a gateway provider

- Good, because it works with any runtime that serves A2A, and later with runtimes that don't.
- Good, because it's a declared component with its own provider, which is how Solaria adds capabilities.
- Bad, because it adds a kind, a provider and a container.

### An `auth` field on the Endpoint

- Good, because describing how callers authenticate would let plan match callers and endpoints.
- Bad, because describing the mismatch doesn't fix it: with Docker Agent on both sides, only "no token" would pass plan.

### Endpoints without a token, on a shared network namespace

- Good, because it needs nothing beyond Docker and Docker Agent: each endpoint listens on loopback, and only containers in the namespace reach it.
- Bad, because it's access control, not authentication: every container in the namespace can call every endpoint, and outside callers can't be let in.
- Bad, because a caller can share only one namespace, so a target's endpoints and callers would all have to share one.

### A fix in Docker Agent's client, contributed upstream

- Good, because it's a few lines, and Docker Agent's own docs list the limitation.
- Bad, because Solaria's features can't depend on a runtime's maintainers accepting and releasing a change.

### A proxy that `docker-agent` adds in front of each endpoint

- Good, because it would need no new kind.
- Bad, because it hides a component in a provider's implementation instead of declaring it, it would be rebuilt for every runtime, and it's the kind of injected capability Solaria avoids.

### A `Gateway` kind that an extension defines

- Good, because agentgateway's code would stay out of the core, and anyone could add a gateway without changing Solaria.
- Bad, because the core needs the kind itself: endpoints reference it, endpoint providers share its network namespace, and calling agents resolve through it. Defining all three across the extension protocol means designing the core reading an extension's outputs, which ADR 0032 doesn't cover.
- Bad, because agents calling each other would wait on extensions, the larger and less certain piece. Gateway providers as extensions get the first benefit without either cost.

## More information

- [Gateway spike](../spikes/2026-12-a2a-gateway.md) and [Docker Agent spike](../spikes/2026-11-docker-agent.md).
- [agentgateway: connect to an agent](https://agentgateway.dev/docs/standalone/latest/documentation/agent/a2a/) and [API key authentication](https://agentgateway.dev/docs/standalone/latest/documentation/configuration/security/authentication/apikey-authn/).
- ADR 0004 (resource model), ADR 0006 (providers and placements), ADR 0008 (digests), ADR 0028 (endpoints), ADR 0029 (`docker-agent`), ADR 0032 (extensions).
