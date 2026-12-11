---
status: accepted
date: 2026-12-02
decision-makers: Renan Tarouco da Fonseca
---

# A Routine runs an agent on a schedule, in the targets that list it

## Context and problem statement

Many agents do their work on a schedule, not when someone asks: an hourly pass over a triage queue, a check for each new release, a review every Friday. An adopter running agents on OpenBot has 13 such schedules across 10 agents. When those agents became a Solaria project, nothing could hold the schedules except annotations, which Solaria never reads (ADR 0008). A teammate who applied the project got the agents but none of their work.

Hosts that run agents on their own already agree on what a schedule is:

- OpenBot's routines: an agent, the instruction for each run, a cron expression and a timezone, plus OpenBot's own policies for missed runs, usage limits, and whether a run goes to the agent's chat or a new thread.
- Managed Agents' deployments (beta, `managed-agents-2026-04-01`): an agent and version, an environment, vaults, the events that open each session, a 5-field POSIX cron expression in an IANA timezone, and a budget. A deployment can be paused, run on demand and archived, and it reports its next runs.

Both keep the schedule as an object of its own, next to the agent. Hosts that run the loop on someone's machine, `claude-agent-sdk` and `gitagent`, have no scheduler.

A schedule is also different from an agent in where it should run. Every teammate may run an agent, but a team's hourly triage must run in one place, or the queue is triaged once per teammate. ADR 0010 left triggers out of v0. How should a project declare its schedules?

## Decision drivers

- A team schedule runs in exactly one place, chosen in the repository.
- Declarative, not normative (ADR 0023): Solaria shares what every scheduling host already follows (cron, a timezone, the task) and leaves the rest to each host.
- Changing a schedule doesn't redeploy the agent or change its digests (ADR 0008).
- Schedules are reviewed in git, like agents.
- Solaria stays a control plane (ADR 0002). It configures hosts that schedule. It doesn't become a scheduler.

## Considered options

- Keep schedules in annotations and in each host's UI.
- A `routines` field on the Agent.
- Routines inline in each Target.
- A `Routine` kind that Targets list (chosen).

## Decision outcome

Chosen option: "A `Routine` kind that Targets list". A schedule names its agent and its task once, a Target decides whether it runs there, and it's a host object with its own state, as it is on both hosts.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Routine
metadata:
  name: triage-queue
spec:
  description: Takes the triage queue to ready-for-planning
  agent: {ref: triager}
  schedule:
    cron: "30 9-19 * * 1-5"
    timezone: America/Sao_Paulo
  task:
    file: routines/triage-queue.md
  providers:
    openbot: {missedRuns: skip, limitPolicy: wait}
---
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata:
  name: team
spec:
  provider: managed-agents
  placement: cloud
  routines: [{ref: triage-queue}]
```

- **The kind.** A `Routine` names one agent (`agent.ref`), a `schedule` and a `task`. These are the only shared fields, because every host that schedules agent runs has them. A `description` is optional.
- **Schedule.** `cron` is a 5-field POSIX expression: minute, hour, day of month, month, day of week, with `*`, lists, ranges and steps; day of week is 0 to 7, where 0 and 7 are Sunday. Seconds, years, `L`, `W`, `#`, `?` and shortcuts such as `@daily` fail validation, since a host may not accept them. `timezone` is an IANA name and is required, so a schedule means the same on every teammate's machine. `validate` parses both.
- **Task.** The message that starts each run: `task.text` inline, or `task.file`, a Markdown file read like instruction files. Exactly one is set.
- **Host options** go under the routine's `spec.providers.<name>`, as an Agent's do (ADR 0004). Examples are OpenBot's missed-run and limit policies and Managed Agents' budget. Each provider checks its own. `validate` reports a routine that uses them, as it reports agents.
- **Targets list routines.** `Target.spec.routines` is a list of `ref`s. A target runs only the routines it lists; when the field is omitted, it runs none. So a team routine runs only from the target the team picks, and a teammate's personal target runs none of them unless it lists them. A routine whose agent the target doesn't receive (`spec.agents`) fails `validate`. A routine that two targets list gets a warning, since it would run twice. Stages that run it on purpose, such as staging and production, can ignore the warning.
- **No scheduler Solaria can write to fails plan.** A provider whose host has no scheduler Solaria can write to fails plan for a target that lists routines, naming the routine and the provider: today `claude-agent-sdk` (`process` and `docker`), `gitagent` and `claude-code` ([ADR 0027](0027-claude-code-provider-agent-files.md)). Claude Code does have schedulers, `/loop` in a session, the desktop app's scheduled tasks and cloud scheduled tasks on claude.ai, but each is set up in a session or an app, not from files or an API Solaria can use. Rendering OS timers (launchd, systemd, cron) or running a poller would make Solaria run things, which ADR 0002 rules out. Whether some other piece should cover hosts without a scheduler is a separate decision.
- **Digest.** A routine has its own digest: RFC 8785 JSON over its agent's name, schedule, task text (a file's contents, not its path) and its provider fields for the target's provider. It's in neither of the agent's digests, so changing a schedule never redeploys the agent, and changing the agent never changes the routine's digest. Plan JSON shows each routine's digest, and the lock file pins it per target, as it pins agents (ADR 0013).
- **State.** A Routine is a host-backed kind (ADR 0004): it gets a `routines` entry in the target's state with its host ID, digest and binding, like vaults (ADR 0016). Providers whose host schedules implement a `provider.RoutineHost` interface. The engine creates and updates routines after the agents they run, and deletes them before. A routine follows its agent's binding: when apply creates a new version of the agent, it updates the routine to run that version, and plan says why.
- **Refresh and drift.** Refresh reads each routine back. A schedule, task or agent changed on the host shows as drift, and apply puts it back. A pause isn't in the spec, so a routine paused on the host isn't drift, and apply leaves it paused.
- **Status.** `solaria status` lists routines next to agents: host ID, schedule, agent, digest, and the next runs, which it works out from the expression. `status -o json` has the same.
- **Managed Agents.** A Routine becomes a deployment. Its agent is the agent's host ID and the version apply bound. Its environment is the one the target gives the agent. Its vaults are the agent's. Its initial events are one user message with the task. Removing a routine from the target archives the deployment, and the host keeps its run history.
- **OpenBot.** When an `openbot` provider exists, a Routine becomes an OpenBot routine. That's for its own ADR. [ADR 0026](0026-openbot-provider-import-file.md) does this with a custom schedule. Its options use OpenBot's own names, `limitPolicy`, `missedPolicy` and `runIn`, so `missedRuns` in the example above is `missedPolicy`.
- **ADR 0008 and ADR 0010.** Schedules that a host runs move from annotations to Routines. Annotations stay for triggers Solaria doesn't manage, such as "every pull request, after CI". Event triggers (webhooks, pull requests) and evals stay out of scope.

### Consequences

- Good, because the agents a team shares carry their schedules, and the repository decides where each one runs.
- Good, because a schedule change is reviewed, planned and applied on its own, without redeploying the agent.
- Good, because only cron, a timezone and the task are shared, and they're what every scheduling host takes.
- Bad, because a project whose targets are all `claude-agent-sdk` or `gitagent` can't run its routines anywhere, until a scheduling host or some other piece covers them.
- Bad, because Managed Agents deployments are beta, so the mapping may change with the API.
- Bad, because a routine shared by two stages warns, and the warning has no way to be silenced yet.

### Confirmation

- `validate` tests cover cron, timezone and task errors, a missing agent, an agent the target doesn't receive, and the warning for a routine two targets list.
- A testscript shows plan failing for a routine on `claude-agent-sdk`, and a schedule change that leaves the agent's digests alone.
- The Managed Agents provider's tests run the engine against the fake API and compare deployment requests with golden files: create, update for a schedule change and for a new agent version, archive, and drift found by refresh.
- `docs/concepts.md`, `docs/resources/` and the Managed Agents provider page describe routines.

## Pros and cons of the options

### Keep schedules in annotations and in each host's UI

- Good, because nothing changes, and ADR 0010 stays as it is.
- Bad, because shared agents arrive without their work, and each teammate recreates schedules by hand.
- Bad, because nothing records where a team schedule runs, so it can run twice or not at all.

### A `routines` field on the Agent

- Good, because the agent and its schedule sit in one file.
- Bad, because every target that applies the agent runs its schedules, so a team routine runs once per teammate.
- Bad, because a schedule change changes the agent's digest and redeploys it.

### Routines inline in each Target

- Good, because a target says exactly what runs there.
- Bad, because the same routine is written again in each target that runs it, such as staging and production.
- Bad, because a task file and a schedule are part of the agents' design, not of a place.

### A `Routine` kind that Targets list

- Good, because a routine is written once and runs where targets list it.
- Good, because it matches both hosts, which keep schedules as objects of their own.
- Bad, because there's one more kind, and a target's `routines` and `agents` must agree.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): a control plane, not an agent framework.
- [ADR 0004](0004-resource-model.md): kinds, references, host-backed kinds and provider passthrough.
- [ADR 0008](0008-agent-identity.md): digests and annotations.
- [ADR 0010](0010-promotion-policy-out-of-scope.md): promotion policy, triggers and evals out of scope.
- [ADR 0013](0013-lock-file-pins-digests.md): the lock file.
- [ADR 0016](0016-vault-scoped-credentials.md): the Vault kind, a host-backed kind with its own state.
- Accepted 2026-12-02, with its implementation. What it settled:
  - `status` doesn't contact any host, so it can't show a pause or the host's reason, as proposed. It works out the next three runs from the applied expression with `internal/cron`, which parses exactly the accepted syntax; a run the host skips still shows. Timezones are read from the IANA database built into the binary (`time/tzdata`), so `validate` answers the same on every machine.
  - `validate` also warns about a routine no target lists, since it never runs.
  - The state entry keeps the routine's own digest, agent and schedule next to the provider's host object, so `status` and the lock compare the routine's digest, not the provider's. Plan JSON shows the routine's digest too.
  - A routine is updated, with the reason in the plan, when its agent is created or updated, or its Environment or one of its vaults gets a new host object (created or replaced).
  - `solaria lock -r <routine>` updates one routine's pin, as `-a` does an agent's. A lock file without routines reads as before.
  - On Managed Agents, refresh hashes the deployment's name, description, agent version, environment, vaults, initial events and schedule, never its status. Fields of the deployment that Solaria sets fail plan when set under `providers.managed-agents`; others, such as `budget`, are sent as they are.
- [ADR 0020](0020-targets-and-environments.md): Targets and Environments.
- [ADR 0023](0023-provider-native-builtin-tools.md): declarative, not normative.
- Managed Agents deployments: `BetaDeploymentService` in `anthropic-sdk-go` v2.15.0 (create, update, pause, unpause, run, archive).
- OpenBot: [the 2026-11 spike](../spikes/2026-11-herdr-and-openbot.md). Its routines were read from a running install on 2026-12-02.
- Grilled 2026-12-02: a kind of its own bound by Targets, a task inline or from a file, only agent, task, cron and timezone shared, the rest per provider, and plan failing where the host has no scheduler. A host-side pause is a candidate shared field later, since both hosts have one.
