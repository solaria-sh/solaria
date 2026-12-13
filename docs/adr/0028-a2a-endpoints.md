---
status: proposed
date: 2026-12-13
decision-makers: Renan Tarouco da Fonseca
---

# An Endpoint lets other systems send an agent work over A2A

## Context and problem statement

An agent definition outlives the work it does. On the host, the agent is a definition, and each piece of work is a session that something starts. Solaria already describes two ways to start one:

- **By hand:** someone runs the command apply recorded (ADR 0014).
- **On a schedule:** a `Routine` runs an agent at the times its cron expression names, in the targets that list it (ADR 0024).

A third way is missing: another system handing an agent work as it happens. Examples are a feed watcher passing an alert to triage, a CI system asking for a review, or a ticketing system routing a request. The open protocol for this is A2A. The agent publishes an Agent Card at an address, and callers send it messages over JSON-RPC, each of which starts a task.

Some runtimes serve A2A themselves, such as Docker Agent with `serve a2a` and Hermes Agent with its A2A adapter. The [Docker Agent spike](../spikes/2026-11-docker-agent.md) ran one by hand and found what serving it safely takes:

- the server must listen on its own name, or its card advertises `localhost`;
- the card is served to any origin, so a token is required;
- the card carries the runtime's version, not the agent's.

How should a definition say that, in some target, an agent takes work over A2A? It has to keep Solaria a control plane (ADR 0002) that applies only what a provider can run (ADR 0006).

## Decision drivers

- What starts an agent's work isn't part of what the agent is. Its digests don't change when its triggers do (ADR 0008).
- The repository decides where a trigger runs, as it does for routines.
- The runtime serves A2A itself. Solaria deploys, tracks and removes what serves it, and is never between a caller and the agent.
- A provider whose host can't serve A2A fails plan, naming the field.
- The same shape as `Routine`, so a reader learns one pattern for triggers.
- Secrets never reach state, digests, logs or plan output.

## Considered options

- An `Endpoint` kind that Targets list.
- A generic `Trigger` kind with types: `a2a`, `schedule` and `webhook`.
- A field on the Target that marks agents as reachable over A2A.
- A field on the Agent.

## Decision outcome

Chosen option: "An `Endpoint` kind that Targets list", because it's a trigger written once and run where targets list it, exactly as a Routine is, and it leaves Routine as it is.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Endpoint
metadata:
  name: triage-inbox
spec:
  description: Alerts from the threat-intel feed
  agent: {ref: triage}
  protocol: a2a
  tokenSecret: TRIAGE_A2A_TOKEN
---
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata:
  name: appsec
spec:
  provider: docker-agent
  placement: docker
  endpoints: [{ref: triage-inbox}]
```

### The kind

An `Endpoint` names one agent (`agent.ref`), a `protocol` and a `tokenSecret`. A `description` is optional.

- **Protocol.** `a2a` is the only value in this ADR. Later ADRs can add others, such as webhooks.
- **Token.** `tokenSecret` is required. It names a secret in the target's secret source, and callers present it as a bearer token. Without one, an endpoint would answer any caller that can reach it, including a script on a web page open on the same machine, since runtimes serve the Agent Card to any origin.
- **Host options** go under `spec.providers.<name>`, as an Agent's and a Routine's do (ADR 0004). Each provider checks its own, and `validate` reports an endpoint that uses them.

### Targets list endpoints

- `Target.spec.endpoints` is a list of `ref`s. A target serves only the endpoints it lists, and none when the field is omitted.
- An endpoint whose agent the target doesn't receive (`spec.agents`) fails `validate`. So do two endpoints in one target that name the same agent and protocol.
- `validate` warns about an endpoint no target lists, as it does about routines.
- An endpoint that several targets list is served in each of them, at each target's own address, with each target's own value for the token.

### Capabilities

A provider whose host can serve endpoints implements a `provider.EndpointHost` interface. For each placement, it declares the protocols it serves. A target that lists an endpoint whose protocol its provider doesn't serve fails plan, before any host call, naming the endpoint and the provider.

Serving `a2a` promises three things about the runtime, as the provider configures it:

- it serves the Agent Card and A2A requests itself;
- it requires the token from callers;
- its card advertises an address that other containers on the target's network can reach.

None of today's providers serves `a2a`. `claude-agent-sdk`, `gitagent`, `claude-code` and `openbot` have no A2A server. Managed Agents starts a session for each message sent through its own API, which is that host's own trigger, not A2A. So an endpoint fails plan on all of them until `docker-agent` (ADR 0029) lands. `stub` serves it, for tests.

### Digest, state and lifecycle

- **Digest.** An endpoint has its own digest, over its agent's name, its protocol, the name of its token secret and its provider fields for the target's provider. Its description is for people, so it isn't in the digest. It's in neither of the agent's digests, so adding an endpoint never redeploys the agent. Plan JSON shows the digest, and the lock file pins it per target, as it pins routines (ADR 0013).
- **State.** An Endpoint is host-backed (ADR 0004). It gets an `endpoints` entry in the target's state, with its host ID, its digest and its binding.
- **Order.** The engine creates and updates endpoints after the agents they serve, and deletes them before.
- **Following the agent.** An endpoint follows its agent's binding. When apply rebuilds the agent's image, it restarts the endpoint on the new image, and plan says why.
- **Refresh.** Refresh reads each endpoint back. One that's missing, stopped or running another image is drift, and the next apply starts it again.

### What apply does on a container placement

For each endpoint a target lists, a provider that serves it:

1. **Starts the server.** The provider starts a container with a restart policy, whose process is the runtime's own server, such as `docker agent serve a2a`. That command belongs to the runtime: Solaria has no server of its own. `solaria apply` starts the container, as it starts the `managed-agents` self-hosted worker (ADR 0012), and runs nothing inside it.
2. **Gives it an address.** The provider puts the target's endpoints on one docker network per target, `solaria-<target>`, each reachable by the endpoint's name. The network is created with the first endpoint and removed after the last. It also makes the runtime advertise an address others can reach: A2A clients send calls to the address in the card, not to the URL they were given. Docker Agent, for example, advertises `localhost` when it listens on every address, and its own address on the network when it listens on its name.
3. **Passes the token.** The token's value goes to the runtime's own authentication, through docker's environment. It never appears in Solaria's arguments, state or output, so the person who applies must have it.
4. **Runs setup once.** An Environment's setup steps (ADR 0022) run once, when the endpoint starts and before its server listens, not before each task. A step that fails stops the server; a container placement's restart policy then runs the steps again, and refresh reports a stopped endpoint as drift.
5. **Sets the card's version, where it can.** Where the runtime lets the provider set it, the card's version is the agent's `resolvedDigest`, so a caller can check which definition will answer. Docker Agent doesn't allow it, so there `solaria status` is where to check.

### Status

`solaria status` lists endpoints next to agents and routines, with:

- the endpoint's address on the target's network;
- its address on the machine, when the provider publishes one;
- the name of its token secret;
- the digest `solaria.lock` pins it to, in a locked target.

`status -o json` has the same. Like the rest of `status`, it reads only the state, so whether an endpoint is still running is what `plan` says: refresh reads each endpoint back, and a stopped one is drift. An agent with an endpoint still has its recorded command, where its provider records one: that stays the manual way to start it.

### What Solaria doesn't do

- **It adds nothing to how the runtime serves.** No listener, no proxy and no protocol adapter: the runtime's own server answers every request. Setup steps run before the server starts and are finished by the time it listens.
- **It isn't in the message path.** Callers reach an endpoint directly, at its address. Solaria isn't running when they do.
- **It doesn't decide what happens between tasks.** How a runtime queues tasks, separates one from the next, and keeps or drops conversations belongs to the runtime, and each provider's page documents it. Docker Agent, for example, keeps one conversation per A2A `contextId`.
- **It doesn't send messages.** Outside systems do, and later perhaps other agents.

### Left to other ADRs

- **Agents calling endpoints.** An agent would declare the endpoints it may call. It waits for its own ADR, and in practice on Docker Agent's A2A client, which doesn't send its token when it fetches the card (see the spike).
- **Other protocols,** such as webhooks.
- **Hosts that don't serve endpoints themselves,** such as `gitagent` and `process`. This is the same gap ADR 0024 leaves for routines on hosts without a scheduler, and it calls for a decision of its own.

### ADR 0002 and ADR 0010

ADR 0002 still holds. Solaria has no `run` command and runs no loop. Apply starts long-running host objects for the endpoints a target lists, as it does for the self-hosted worker, and the runtime inside them runs each task.

When this ADR is accepted, ADR 0010 gets a sentence: endpoints that a host serves over A2A come into scope, as routines did, and other event triggers stay out.

### Consequences

- Good, because outside systems can send an agent work at an address, over an open protocol, without a script per agent.
- Good, because what starts an agent's work stays out of what the agent is: the same agent can take A2A messages in one target and run only by hand in another, with the same digests.
- Good, because triggers follow one pattern: a kind written once, listed by targets, with its own digest and state.
- Good, because Solaria stays a control plane: hosts serve endpoints, and what a host can't serve never reaches it.
- Bad, because an endpoint fails plan on every provider until `docker-agent` lands.
- Bad, because the token's value sits in the container's configuration, where `docker inspect` shows it. Anyone who can run `docker inspect` can already control the host.
- Bad, because what happens between tasks differs by runtime, so each provider's page has to say.
- Bad, because there's one more kind, and a target's `endpoints` and `agents` must agree.

### Confirmation

- `validate` tests: an endpoint's agent missing or not received by the target, a missing `tokenSecret`, an unknown protocol, two endpoints for the same agent and protocol in one target, and the warning for an endpoint no target lists.
- A testscript shows plan failing for an endpoint on a provider that doesn't serve `a2a`, and adding an endpoint leaving the agent's digests alone.
- Engine tests with a fake provider that implements `EndpointHost`: create after the agent, restart when the agent's image changes, drift when the endpoint stops, and delete before the agent, with the network's removal.
- A testscript of `status` and `status -o json` for an endpoint.
- Each provider that serves `a2a` adds golden tests of how it starts its runtime's server, and an opt-in integration test. That test sends a real A2A message, with the token, from another container on the target's network.

## Pros and cons of the options

### An `Endpoint` kind that Targets list

- Good, because it's written once and served where targets list it, which is how Routine works.
- Good, because Routine doesn't change.
- Bad, because a second trigger kind means triggers are read across two kinds, not one.

### A generic `Trigger` kind with types

- Good, because every trigger, A2A, schedule or webhook, would be one kind.
- Bad, because either Routine, accepted and shipped in ADR 0024, would fold into it as a breaking change, or schedules would have two ways to be declared.
- Bad, because the types share almost nothing beyond the agent they name: a schedule has cron and a task, and an A2A endpoint has a token and an address.

### A field on the Target

This was this ADR's first draft: `spec.services` listed the agents a target ran as services, and every other agent was a job.

- Good, because it's one field, and no new kind.
- Bad, because it gives the agent a lifetime, job or service, that belongs to what starts its work. That doesn't fit hosts that keep the agent themselves, such as Managed Agents or OpenBot.
- Bad, because "service" already means the agent in `docs/concepts.md`'s analogy, where agents are to targets what services are to clusters.

### A field on the Agent

- Good, because the agent and how it's reached would sit in one file.
- Bad, because every target that applies the agent would serve it, and adding a trigger would change the agent's digests.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): Solaria never runs the loop.
- [ADR 0004](0004-resource-model.md): kinds, references, host-backed kinds and provider fields.
- [ADR 0006](0006-providers-and-placements.md): providers declare what they run, and plan checks it.
- [ADR 0008](0008-agent-identity.md): digests; an endpoint is in neither of the agent's.
- [ADR 0010](0010-promotion-policy-out-of-scope.md): triggers out of scope, which this amends for A2A endpoints a host serves.
- [ADR 0012](0012-environment-level-host-objects.md): the self-hosted worker, a long-running container apply already starts.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): the recorded command, the manual way to start an agent.
- [ADR 0022](0022-environment-setup-steps.md): setup steps, which an endpoint runs once when it starts.
- [ADR 0024](0024-routines.md): routines, the pattern this follows.
- [ADR 0029](0029-docker-agent-provider.md): the first provider that serves `a2a`.
- The [Docker Agent spike](../spikes/2026-11-docker-agent.md): what serving A2A takes, run by hand.
- The [A2A protocol](https://a2a-protocol.org/).
