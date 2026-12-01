---
status: proposed
date: 2026-11-23
decision-makers: Renan Tarouco da Fonseca
---

# Agents run as jobs or as services

## Context and problem statement

On every placement where the caller starts the agent (`process` and `docker` for `claude-agent-sdk`, and `gitagent`), apply produces something to run and records how to run it (ADR 0014). The caller runs it with one task; the runtime runs the loop once, prints the result and exits. This ADR calls that a **job**.

A job has no address. Nothing can hand it work except whoever holds its command, so one agent can't ask another a question, and an agent that watches a feed can't pass an alert on to the agent that triages it. Teams that build several agents that work together, such as a security team whose agents triage alerts and consult each other, need agents that stay up at an address and take work as it arrives.

Some agent runtimes already do this themselves: they keep an agent running and answer requests over the A2A protocol, as Docker Agent's `docker agent serve a2a` and Hermes Agent's A2A adapter do. How does a target say that an agent runs as a service, and what does Solaria do about it, given that Solaria never runs an agent loop (ADR 0002) and only applies what the declared provider supports (ADR 0006)?

## Decision drivers

- Jobs stay the default and don't change: existing targets, images, invocations and digests stay as they are.
- Whether an agent runs as a job or a service is a choice about deployment, made per target. The same agent can be a job in one target and a service in another.
- Hosts run services. Solaria defines, deploys and tracks them, as it does agents: it never puts code into a runtime to give it something the runtime can't do, and it's never in the path between a caller and a service.
- A service speaks an open protocol, so callers don't depend on Solaria.
- What a provider's runtime can't serve fails plan, naming the field.
- Secrets never reach state, digests, logs or plan output.

## Considered options

- Jobs only: callers build their own servers around `status -o json`.
- A Solaria process that serves agents, such as a `solaria serve` command: it takes messages on the host and starts a job for each.
- A listener that Solaria builds into each agent's image, such as the `claude-agent-sdk` launcher taking tasks from the network.
- A run mode on the target, served by the runtime itself, on providers that declare they can.

## Decision outcome

Chosen option: "A run mode on the target, served by the runtime itself", because runtimes already serve agents, and Solaria then only does what it does for every host object: deploy it, track it and remove it.

### Declaring it

A target lists the agents it runs as services in `spec.services`. Every other agent is a job, as today.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: appsec}
spec:
  provider: <a provider whose runtime serves A2A>
  placement: docker
  services:
    agents: {selector: {matchLabels: {stack: appsec}}}
    tokenSecret: APPSEC_A2A_TOKEN    # callers present it as a bearer token
```

- `services.agents` is required. It selects among the agents the target receives, with the same selector as `spec.agents`. A selector that matches no agent gets a warning from `validate`.
- `services.tokenSecret` is required. It names a secret in the target's secret source, and every service in the target requires it from callers as a bearer token. Without one, a service would answer any caller that can reach it, including a script on a web page open on the same machine: runtimes serve the Agent Card to any origin (see the Docker Agent spike).
- Every service speaks A2A. Later ADRs can add other protocols.
- `spec.services` describes the deployment, so it isn't part of any digest (ADR 0008). Moving an agent between job and service changes nothing about the agent.
- A service agent can't have `spec.inputs.workspace.path` bound, since a service isn't started from a folder on the caller's machine. `validate` fails, naming the target and the agent.

### Capabilities

A new capability, `Services`, lists the protocols a provider's runtime serves on a placement: `a2a`, or nothing. Declaring `a2a` promises three things about the runtime, as the provider configures it:

- it serves the Agent Card and A2A requests itself;
- it requires a bearer token from callers;
- its card advertises an address that other services on the target's network can reach.

Plan checks the capability before any host call: `spec.services` on a provider and placement without `a2a` fails plan, naming the target and the field.

None of today's providers declares `Services`: `claude-agent-sdk`, `gitagent` and `managed-agents` have no runtime that serves an agent, and Solaria doesn't add one. So `spec.services` fails plan on all of them until a provider whose runtime serves A2A lands, in its own ADR. `stub` declares it, for tests.

### What apply does

On a provider that declares `Services`, for each service agent:

1. **The service.** The provider deploys the agent as a host object the host keeps running. On a container placement, that's a container started with a restart policy, whose process is the runtime's own server, such as `docker agent serve a2a`. That command belongs to the runtime, as `run --exec` does for a job: Solaria has no serve command of its own. `solaria apply` starts the container, as it starts the `managed-agents` self-hosted worker (ADR 0012), and runs nothing inside it.
2. **The address.** Services in a target reach each other by name. On a container placement, the provider puts them on one docker network per target, `solaria-<target>`, with each agent's name as its alias. The network is created with the first service and removed after the last one is destroyed. It isn't a plan step of its own; each service's plan shows the network it joins.

   The provider also makes the runtime advertise an address that other services can reach. A2A clients send calls to the address in the card, not to the URL they were given, so a card that advertises `localhost` can't be called from another container. Docker Agent, for example, advertises `localhost` when it listens on every address, and its own address on the network when it listens on its agent's name.
3. **The token.** The provider passes the value of `tokenSecret` to the runtime's own authentication. The value reaches the container through docker's environment, never Solaria's arguments, state or output, so the person who applies must have it.
4. **The identity.** Where the runtime lets the provider set its A2A Agent Card's version, the provider sets it to the agent's `resolvedDigest`, so a caller can check which definition will answer. Docker Agent doesn't: its card carries its own version. There, `solaria status` is where to check which definition a service runs.
5. **Setup.** An Environment's setup steps (ADR 0022) run once, when the service starts and before its server listens, not before each task. A step that fails stops the service, which refresh reports as drift. Steps that must run for every task belong in the job that sends it.

### What Solaria doesn't do

- **It adds nothing to how the runtime serves.** No listener, no proxy, no protocol adapter: the runtime's own server answers every request. A runtime that can't serve fails plan. Setup steps run before the server starts, as they run before any run, and are finished by the time it listens.
- **It isn't in the message path.** Callers reach a service directly, at its address. Solaria isn't running when they do.
- **It doesn't decide what happens between tasks.** How a runtime queues tasks, separates one task from the next, and keeps or drops sessions belongs to the runtime. Each provider's page documents what its runtime does, and its capabilities name what it can't. Docker Agent, for example, keeps one conversation per A2A `contextId`, in a database file the provider decides where to put.
- **It doesn't send tasks.** A person, a script, a scheduler or another agent does.

### Status, state and refresh

- `status` shows a service's address on the target's network, its address on the machine when the provider publishes one, the name of its token secret, and whether it's running. `status -o json` gives the agent a `service` object with `protocol`, `url`, `hostUrl`, `tokenSecret` and `running`, beside its `invocation` when the runtime also runs as a job.
- The binding records the service's host object, such as the container's name and ID, beside the image.
- Refresh inspects the service as well as the image. A service that's missing, stopped or running another image is drift, and the next apply starts it again.
- Destroy removes the service, then the image, then the network once no service uses it.

### Calling other services

How an agent declares the services it may call, and how a provider renders that into its runtime's own A2A client, is decided in its own ADR. It depends on which runtimes can call A2A agents, and it changes what an agent is, so it reaches the digests, unlike this ADR.

### ADR 0002

ADR 0002 still holds: Solaria has no `run` command and never runs the loop. Apply starts long-running host objects for targets that declare services, as it already does for the `managed-agents` self-hosted worker, and the runtime inside them runs each task. When this ADR is accepted, ADR 0002 gets a note that points here.

### Consequences

- Good, because an agent can be reached at an address, over an open protocol, by any A2A client.
- Good, because Solaria stays a control plane: hosts run services, and what a host can't run never reaches it.
- Good, because jobs don't change, and one agent can be a job in one target and a service in another, with the same digests.
- Bad, because `spec.services` fails plan on every provider until one whose runtime serves A2A lands.
- Bad, because secrets move from run time to apply time. Whoever applies needs them, and they sit in the container's configuration, where `docker inspect` shows them. Anyone who can run `docker inspect` can already control the host.
- Bad, because what happens between tasks differs by runtime. Two providers can serve the same agent with different queueing and isolation, so their pages have to say.
- Bad, because services always require a token, so a runtime whose A2A client can't send one can't call them. Docker Agent's client sends its headers on calls but not when it fetches the card, so until that's fixed upstream, Docker Agent can serve but can't call a service. Calling services is decided in its own ADR.

### Confirmation

- Validation tests: `spec.services` on a provider without `a2a`, a missing `tokenSecret`, a bound `workspace.path` on a service agent, and a selector that matches no agent.
- Engine tests with a fake provider that declares `Services`: start, replace on change, drift when the service stops, the destroy order and the network's removal.
- A testscript of `status` and `status -o json` for a service.
- Each provider that declares `Services` adds golden tests of how it starts its runtime's server, and an opt-in integration test that sends a real A2A message to it, with the token, from another container on the target's network.

## Pros and cons of the options

### Jobs only

- Good, because Solaria doesn't change.
- Bad, because every team writes and runs its own server around the invocation, with its own protocol and authentication.

### A Solaria process that serves agents

- Good, because each message gets a fresh job, which separates tasks the most.
- Bad, because Solaria becomes a process that sits in the message path and starts runs, which ADR 0002 rules out.
- Bad, because it needs the docker socket to start containers, which controls the host.

### A listener Solaria builds into each image

- Good, because it would work with `claude-agent-sdk` today.
- Bad, because Solaria would give a runtime a capability it doesn't have, which breaks the contract that plan applies only what the declared provider supports.
- Bad, because Solaria's code would sit in the message path inside every agent.

### A run mode served by the runtime

- Good, because runtimes already serve agents over A2A, so Solaria only deploys and tracks them.
- Good, because the capability check keeps it honest: a provider either serves or fails plan.
- Bad, because it depends on providers whose runtimes serve, and none exists yet.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): Solaria never runs the loop.
- [ADR 0006](0006-providers-and-placements.md): providers declare capabilities, and plan checks them.
- [ADR 0008](0008-agent-identity.md): what digests include; `spec.services` isn't part of them.
- [ADR 0012](0012-environment-level-host-objects.md): the self-hosted worker, a long-running container apply already starts.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): jobs, the launcher and the invocation.
- [ADR 0022](0022-environment-setup-steps.md): setup steps, which a service runs once when it starts.
- The [Docker Agent spike](../spikes/2026-11-docker-agent.md): what one runtime that serves A2A does, run by hand.
- The [A2A protocol](https://a2a-protocol.org/).
- Runtimes that serve A2A: [Docker Agent](https://docker.github.io/docker-agent/features/cli/) (`docker agent serve a2a`, with `--auth-token`), and [Hermes Agent](https://hermes-agent.nousresearch.com/docs/user-guide/messaging/a2a).
- [ADR 0025](0025-docker-agent-provider.md) proposes the first provider whose runtime serves A2A, `docker-agent`. To follow in their own ADRs: how agents declare the services they may call; the Memory kind.
