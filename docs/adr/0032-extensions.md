---
status: proposed
date: 2026-12-13
decision-makers: Renan Tarouco da Fonseca
---

# Extensions host kinds outside Solaria's core, as programs it plans and applies

## Context and problem statement

A trigger starts an agent's work. Solaria describes two that a host runs itself: a `Routine`, on a schedule (ADR 0024), and an `Endpoint`, over A2A (ADR 0028, proposed in [solaria-sh/solaria#73](https://github.com/solaria-sh/solaria/pull/73)). Both fail plan when the target's host can't run them:

- `gitagent`, `claude-agent-sdk` and `docker-agent` have no scheduler, so a target that lists routines fails plan on them.
- Nothing listens in front of a `process` agent, so an endpoint fails plan there.
- A webhook trigger, which some teams need for "every pull request", would need a kind of its own and a host for it on every provider.

These are common setups, and their users should get them out of the box. Pointing everyone at Kubernetes or Terraform to run a scheduler is too much. But the core shouldn't run workloads either (ADR 0002), and ADR 0024 already rejected rendering OS timers or running a poller from the core.

Kubernetes solves a similar problem with custom resource definitions: a kind and its schema are registered from outside, and a controller in its own repository implements them. Terraform runs every provider as a separate program that it starts during plan and apply. ADR 0006 kept Solaria's providers compiled in for v0, and said out-of-process plugins come later.

How can a host for a trigger, or a new kind altogether, be defined and implemented outside the core, in its own repository, and still be planned and applied like any other resource?

## Decision drivers

- The core stays a control plane: it plans and applies, and never runs a workload (ADR 0002).
- An extension takes part in the same workflow as everything else: `validate`, `plan`, `apply`, refresh, `destroy`, state and the lock file.
- Extensions live in their own repositories and can be written in any language.
- What runs is pinned and verified, as Solaria's own releases are.
- Capability checks keep working: when nothing can host an object, plan fails, naming it.
- An extension sees only the secrets its objects name, and secrets never reach state, digests, logs or plan output.
- One mechanism that can later carry the out-of-process providers ADR 0006 deferred.

## Considered options

- Extensions as programs Solaria starts and talks to over JSON-RPC on stdio, declared and pinned in the project.
- Go plugins compiled into a custom Solaria build.
- Extensions as container images, run by docker.
- The core runs schedulers and listeners itself.

## Decision outcome

Chosen option: "Extensions as programs Solaria starts and talks to over JSON-RPC on stdio", because it's how Terraform's providers work, it needs nothing installed beyond the extension itself, and any language can implement it.

An extension does one or both of these:

- **Hosts a core kind** on targets whose provider can't: for example, it runs `Routine`s for `docker-agent` targets.
- **Defines a kind of its own,** with its schema: for example, a `Webhook` trigger.

### Declaring an extension

A project declares each extension it uses as an `Extension`, and a target lists the ones it uses:

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Extension
metadata: {name: cron}
spec:
  source: github.com/example/solaria-cron   # releases hold one executable per platform
  version: 0.3.1
---
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: appsec}
spec:
  provider: docker-agent
  placement: docker
  routines: [{ref: feed-check}]
  extensions: [{ref: cron}]                 # hosts the routines docker-agent can't
```

- **Fetching.** `solaria get` downloads the release for this machine's platform into `.solaria/extensions/`. It records the file's SHA-256 in `solaria.lock`, under `extensions`, for each platform it fetched. Every later command checks the file against the lock before starting it, and fails on a mismatch. `validate` and `plan` never download: a missing extension fails with the command that fetches it.
- **Versions.** `version` is exact. Changing it is a reviewed change to the project, and `solaria get` updates the lock.
- **Targets opt in.** A target uses only the extensions it lists, so a team's personal targets don't start them by accident.

### What an extension says about itself

Solaria starts the extension's executable and sends `initialize` over JSON-RPC 2.0, one message per line on stdin and stdout. The extension answers with:

- the protocol version it speaks, its name and its version;
- **the kinds it defines,** each with its `apiVersion`, its `kind` and its JSON Schema (draft 2020-12);
- **the hosts it implements:** for each kind, core or its own, the providers and placements it can host it for;
- for each kind, whether its objects are listed by targets, as routines are, and which fields name an agent.

The process exits when the command ends. An extension runs only while a Solaria command runs, like a compiled-in provider.

### Kinds of its own

- **Documents.** An extension's kinds use its own API group, such as `cron.ext.solaria.sh/v1alpha1`, never `solaria.sh`. Solaria reads documents in the group of an extension the project declares, and ignores other groups as it does today (ADR 0004).
- **Validation.** `validate` checks each such document against the extension's schema, with file, line and column, as it checks core kinds. References to core kinds, such as an agent, are checked by the core.
- **Editors.** `solaria schema` adds the extensions' kinds to the schema it prints, so editors complete them from the project's schema file. The schema published at solaria.sh covers core kinds only.
- **Targets.** A target lists an extension kind's objects next to the extension: `extensions: [{ref: hooks, objects: [github-pr]}]`.
- **Digests.** The core computes each object's digest, from RFC 8785 canonical JSON over its spec, as for routines. It's in no agent's digest.

### Hosting a core kind

For each host-backed object a target lists, such as a routine or an endpoint, the engine picks its host in this order:

1. the target's provider, when it implements the kind's host interface (`RoutineHost`, `EndpointHost`);
2. otherwise, an extension the target lists that hosts the kind for this provider and placement;
3. otherwise, plan fails, naming the object, the provider and the extensions the target lists.

So ADR 0024's "no scheduler fails plan" becomes "fails plan unless an extension the target lists hosts it". The same goes for endpoints.

### Plan, apply, refresh and destroy

The protocol mirrors the host interfaces the compiled-in providers implement: `validate`, `plan`, `apply`, `read` and `destroy`, one object at a time.

- **What the extension receives.** The object, the target's provider and placement, and the state entries of what the object depends on. For a routine, that's its agent's binding: the recorded command and the agent's endpoint, when it has one.
- **Order.** The engine plans and applies extension objects after the agents and host objects they depend on, and deletes them before.
- **State.** Each object gets an entry under `extensions` in the target's state: its logical ID, its digest, its host ID, its binding, and the extension's name and version. Changing the extension's version plans an update, as changing a runtime's version does.
- **Drift.** Refresh calls `read`. An object changed or removed outside Solaria shows as drift, and apply puts it back.

### Where an extension's work runs

What an extension deploys does the work: a scheduler container, a webhook receiver, a cloud function, a timer on a machine. Each is a host object that `read` can see and `destroy` can remove, as the `managed-agents` self-hosted worker is. The core never keeps a process running, so ADR 0002 holds. What the core won't do itself, such as installing a timer, an extension can do, because it's code the project chose, pinned and reviewed.

An extension that starts agent runs should use what the agent's host offers. For example, a scheduler for `docker-agent` targets would send each run's task to the agent's Endpoint over A2A, so it never needs the docker socket, which controls the host.

### Isolation and secrets

- **Environment.** Solaria starts an extension with an empty environment plus a minimal `PATH`, its cache folder, and the secrets its objects name, read from the target's secret source. Nothing else from the caller's environment reaches it.
- **Secrets in transit.** A secret's value reaches the extension only in the call that needs it, and the extension must not return it. Solaria records names, never values.
- **Output.** The extension's stderr is shown during the command, as a build's output is, and stdout carries only the protocol.

### Out-of-process providers

ADR 0006's out-of-process providers use the same declaration, fetching, transport and isolation. A later ADR adds the provider methods to the protocol: capabilities, rendering, the invocation and the agent lifecycle. Compiled-in providers stay as they are.

### Consequences

- Good, because routines and endpoints can run on every provider that has an extension for them, without changing the core.
- Good, because new trigger types, such as webhooks, can ship from their own repositories, on their own schedule.
- Good, because extensions follow the same workflow, state and lock file as everything else, so a team reviews them in the same way.
- Good, because the transport is ready for the out-of-process providers ADR 0006 deferred.
- Bad, because an extension is code that runs during apply with the secrets its objects name, so a team has to trust it as it trusts a provider.
- Bad, because the protocol becomes a public contract that Solaria has to version and keep compatible.
- Bad, because a project with extensions needs `solaria get` before it validates, and that step needs the network once.
- Bad, because extension kinds aren't in the published schema, so editors need the project's own schema file.

### Confirmation

- Protocol tests run the engine against a fake extension written in Go, built into a test binary. They cover:
  - `initialize`, schema validation of an extension kind, and the host order;
  - plan, apply, refresh and destroy, a protocol version mismatch, and a crash in the middle of a call.
- Lock tests: `solaria get` records checksums, and a changed file fails before it starts.
- Isolation tests: the extension's environment holds only what's listed, and a secret's value never reaches the state, the plan or the logs.
- A testscript: plan fails for a routine on `docker-agent` without an extension, and passes with a fake one that hosts it.
- A reference extension in its own repository, one that runs routines for `docker-agent` targets by sending each task to the agent's Endpoint, settles the protocol before this ADR is accepted.

## Pros and cons of the options

### Programs over JSON-RPC on stdio

- Good, because any language that reads and writes lines can implement it, as with MCP and LSP.
- Good, because it's how Terraform runs its providers, so it fits Solaria's model.
- Bad, because Solaria has to fetch, verify and start programs, which it doesn't do today.

### Go plugins in a custom build

- Good, because extensions would be ordinary Go code, with no protocol to define.
- Bad, because each team would build and distribute its own Solaria binary, and two teams' binaries wouldn't agree.
- Bad, because extensions would have to be written in Go.

### Container images run by docker

- Good, because an image is pinned by digest and isolated by docker.
- Bad, because every machine that plans would need docker, including those that only use `process` or `managed-agents`.

### The core runs schedulers and listeners

- Good, because nothing extra is installed.
- Bad, because the core would run workloads, which ADR 0002 rules out, and ADR 0024 already rejected for timers.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): a control plane, not an agent framework.
- [ADR 0004](0004-resource-model.md): kinds, API groups, references and host-backed kinds.
- [ADR 0006](0006-providers-and-placements.md): providers and placements, and the out-of-process plugins it deferred.
- [ADR 0012](0012-environment-level-host-objects.md): the self-hosted worker, the kind of host object an extension deploys.
- [ADR 0013](0013-lock-file-pins-digests.md): the lock file, which also pins extension checksums.
- [ADR 0024](0024-routines.md): routines, and why the core doesn't schedule.
- ADR 0028, proposed in [solaria-sh/solaria#73](https://github.com/solaria-sh/solaria/pull/73): Endpoints, the A2A trigger.
- [Kubernetes custom resources](https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/custom-resources/), and Terraform's [plugin framework](https://developer.hashicorp.com/terraform/plugin), which runs providers as separate programs.
