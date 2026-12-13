---
status: proposed
date: 2026-12-01
decision-makers: Renan Tarouco da Fonseca
---

# A `herdr` placement: `process` runs on any machine Herdr reaches

## Context and problem statement

The `process` placement runs on the machine that starts it (ADR 0014), and the container placements run wherever the `docker` command that apply drives points. Teams also want agents on other machines, such as a server or a VM per customer, where people can see what's running without logging in to each one.

[Herdr](https://herdr.dev) does that for any program. A small server, herdr-core, runs on each machine. `hc run --on <machine> <command>` starts a program there in a terminal that outlives the app that started it, machines join over SSH, and a program reports its status through OSC 7501, an open escape sequence, which Herdr's desktop and phone apps show.

The [Herdr spike](../spikes/2026-11-herdr-and-openbot.md) found that Herdr runs no agent loop and reads no agent definition, so it can't be a provider (ADR 0006). It decides where a program runs and keeps it running, which is what a placement is. The spike proposed a `herdr` placement for when a remote `process` is needed. What should it be?

## Decision drivers

- The same agents and digests as on `process`: only the machine changes, and the Target says which.
- Solaria still doesn't start runs (ADR 0002). It records the command, and people, scripts or agents start it through `hc`.
- Runs are as hermetic as on `process` (ADR 0014), and the checks behind that run on the machine that runs the agent, not the one that applies.
- Solaria adds nothing to Herdr, and uses `hc` as documented.
- Secrets never reach state, logs or the bundle, and Solaria doesn't carry them to another machine either.

## Considered options

- A `herdr` placement for providers that have a `process` placement.
- A `herdr` provider.
- No integration: callers wrap the recorded command in `hc run` themselves.
- An `ssh` placement: `process` on another machine over plain SSH, without Herdr.

## Decision outcome

Chosen option: "A `herdr` placement for providers that have a `process` placement", because it reuses everything `process` already does, bundle, launcher and isolation, and adds only where the process runs and how Solaria reaches that machine.

### Declaring it

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: box}
spec:
  provider: claude-agent-sdk
  placement: herdr
  environments: [{ref: isolated}]                        # isolation: srt, checked on the machine
  inputs:
    workspace: {path: /srv/agents/review}                # a folder on the machine
  secrets: {source: dotenv, path: /srv/agents/box.env}   # a file on the machine
  providers:
    claude-agent-sdk:
      herdr: {machine: box}                              # from hc machine ls
```

- `providers.<provider>.herdr.machine` names a machine from `hc machine ls`. Omitted, it means this machine: a `process` run in a Herdr terminal.
- On another machine, the Target's paths are paths on that machine. `inputs.workspace.path` and `secrets.path` must be absolute there, and `validate` fails on a relative one.
- On another machine, `inputs.workspace.path` is required. "The folder the run starts in" means nothing there.
- On another machine, `secrets.source` must be `dotenv`, and the file lives on that machine. Solaria doesn't copy secret values to another machine, and herdr-core's environment there isn't the caller's. Someone puts the file there, as they put a self-hosted environment's key in place (ADR 0012).
- Like the rest of the Target, none of this is part of any digest.

### Which providers

A provider offers `herdr` when it has a `process` placement. Today that's `claude-agent-sdk`. `docker-agent` (ADR 0029) would offer it once it has a `process` placement of its own.

The capabilities are those of `process`, judged on the machine. Packages aren't installed. The network and resources aren't enforced unless the Environment's isolation is `srt`. A read-only workspace needs `srt`. A sandbox image fails plan. Setup steps (ADR 0022) run through the launcher on the machine, as on `process`, with their secrets from the dotenv file there.

### What plan checks on the machine

Through `hc run --on <machine>`, which waits like a shell, plan checks:

- that the machine is in `hc machine ls` and answers;
- the runtime the provider needs (Node 18.14 or later, or Python 3.10 or later), and `srt`, plus bubblewrap, socat and ripgrep on Linux, when the Environment's isolation is `srt`;
- the managed settings files ADR 0014 warns about, on that machine;
- that the workspace folder and the dotenv file exist.

So plan needs `hc`, and the machine must be up.

### What apply does

1. **Render.** The bundle is rendered as on `process` (ADR 0014), here, without installing the SDK.
2. **Copy.** The bundle is copied to the machine, to `~/.solaria/<provider>/<target>/<agent>/<id>/`. herdr-core documents no way to copy files, so the copy goes over SSH, to the same host. Herdr adds machines from the SSH configuration's named hosts, so one name serves both (UNVERIFIED).
3. **Install.** The SDK is installed on the machine through `hc run --on <machine>`. Its packages carry a Claude Code binary built for one platform, so a copy from another machine might not run there. The package cache lives on the machine.
4. **Record.** Apply records the command that starts the launcher there.
5. **Clean up.** It removes the agent's previous bundle on the machine.

### The command it records

```
hc run --on box -- node /home/agent/.solaria/claude-agent-sdk/box/review/3f9c1a0d2b7e/launch.mjs
```

- **The task** goes after it with `-p`, as on `process`. Reading the task from stdin through `hc` is UNVERIFIED, so the invocation says `stdin: false`.
- **The workspace** is `path`: the launcher works on the bound folder wherever it starts, as on `process` with `inputs.workspace.path` (ADR 0017).
- **The environment:** `env` is empty and `envFile` is the path on the machine, since the secrets come from there.
- **Waiting:** the command waits until the run ends. A caller that doesn't want to wait adds `--bg`.
- **Naming:** it sets no `--name`, because one agent can run many times at once. Herdr names each terminal.
- **The result:** whether `hc run` passes the program's stdout and exit code back to the caller, and keeps stdout apart from stderr, is UNVERIFIED. A terminal has one output stream. If they mix, the invocation records no `result` on `herdr`, and this ADR is amended before it's accepted.
- **Isolation:** the launcher's prelude still allows only its listed variables, so `HC_TERMINAL_ID` and `hc` don't reach the agent. An agent can't start helpers through Herdr unless a later ADR opts it in, as the spike describes.

### Status in Herdr

The launcher reports `working` and `done` through OSC 7501 when stderr is a terminal (ADR 0030), so runs on `herdr` show their status in Herdr's apps with nothing more from this placement. Under `hc run`, stderr is a terminal. Whether those bytes also reach the caller of `hc run`, mixed into the output it reads, is UNVERIFIED, and belongs with the question about the result above.

### Refresh, drift and destroy

- The host ID is `<machine>:<bundle folder>`, and the version is the bundle's ID.
- Refresh hashes the bundle's files on the machine, as `process` does here. A file edited there shows as drift, and a bundle without its SDK shows as gone. An unreachable machine fails refresh, rather than reporting the agent gone.
- Destroy removes the agent's bundles on the machine.
- A reboot doesn't matter to a run started with the recorded command: each run starts fresh, and nothing Solaria applies lives in a terminal.

### Triggers

A `herdr` placement runs no trigger types: no routines (ADR 0024) and no endpoints (ADR 0028). Herdr has no scheduler of its own. After a reboot, it gives a lost terminal a shell in its last folder and never runs its command again, so an endpoint's server would stay down until someone noticed. Agents on different machines also share no network on which to find each other by name. This can be revisited if Herdr gains restarts.

### ADR 0002

Solaria records the command, and people, scripts and agents start it through `hc`. Apply prepares the machine, copying, installing and checking, as it runs `npm install` here on `process`.

### Consequences

- Good, because the same agent, with the same digests, runs on any machine Herdr reaches, and the machine is one field on the Target.
- Good, because runs show in Herdr's apps with their status, on a desktop or a phone, and people can attach, read and steer them.
- Good, because the checks that keep a run hermetic run on the machine that runs it.
- Bad, because Solaria reaches a machine two ways: `hc` to run and check, SSH to copy.
- Bad, because the secrets file must be put on each machine by hand, outside Solaria.
- Bad, because, as on `process`, nothing installs packages or isolates a run unless the Environment asks for `srt`.
- Bad, because `herdr` runs no routines and no endpoints.
- Bad, because several of `hc`'s behaviors are UNVERIFIED: stdout, stderr and exit codes through `hc run`, stdin, and machine names as SSH hosts.

### Confirmation

- Unit tests against a fake `hc` behind an interface, as `internal/providers/container` wraps the `docker` command: plan's checks, apply's copy and install, refresh and destroy.
- Golden tests of the recorded command and invocation.
- Validation tests: a relative path on another machine, a missing workspace path there, the `env` secret source there, and `herdr` on a provider without `process`.
- An opt-in integration test, under `SOLARIA_IT_HERDR=1`, with a real herdr-core and a machine added over SSH to this one. It applies an agent, runs its recorded command through `hc run --on`, reads the result and exit code, and destroys it. It settles each UNVERIFIED item before this ADR is accepted.

## Pros and cons of the options

### A `herdr` placement

- Good, because it reuses the `process` bundle, launcher and isolation unchanged.
- Good, because it brings Herdr's apps, status and steering to Solaria's agents.
- Bad, because it depends on Herdr being installed on both machines.
- Bad, because the copy needs SSH alongside `hc`.

### A `herdr` provider

- Bad, because Herdr runs no agent loop and reads no definition, so a provider would have nothing to render an Agent into. Making Herdr run agents would mean adding code to it.

### No integration

- Good, because it works today: `hc run --on box --bg <recorded command>`.
- Bad, because the bundle and the runtime have to be on the machine already. Solaria can't put them there, check the machine's runtime and managed settings, or notice drift there.

### An `ssh` placement

- Good, because it needs nothing but SSH, so it works on any machine.
- Good, because it would share the copy and check code with `herdr`, so it can be added later.
- Bad, because a run ends when the connection drops, and nothing shows its status or lets people watch it.

## More information

- [The Herdr and OpenBot spike](../spikes/2026-11-herdr-and-openbot.md): what Herdr is, and why it's a placement.
- [ADR 0002](0002-control-plane-not-agent-framework.md): Solaria doesn't start runs.
- [ADR 0006](0006-providers-and-placements.md): providers and placements.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): the `process` placement, the launcher and hermetic runs.
- [ADR 0017](0017-run-inputs.md): the workspace.
- [ADR 0022](0022-environment-setup-steps.md): setup steps, which the launcher runs on the machine.
- [ADR 0024](0024-routines.md) and [ADR 0028](0028-a2a-endpoints.md): routines and endpoints, neither of which `herdr` runs.
- [ADR 0030](0030-launcher-reports-status.md): the launcher's OSC 7501 status, which Herdr shows.
- Herdr: [herdr-core](https://herdr.dev/core/), [the guide for agents](https://github.com/herdrdev/herdr-app/blob/master/defaults/AGENTS.md); `hc --skill` prints the manual.
