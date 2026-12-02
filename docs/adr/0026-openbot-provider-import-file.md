---
status: accepted
date: 2026-12-02
decision-makers: Renan Tarouco da Fonseca
---

# The `openbot` provider writes an OpenBot import file and prints the steps it can't do

## Context and problem statement

OpenBot is a desktop app, also run as a self-hosted server, that hosts agents with their own instructions, skills, routines and MCP servers. An adopter runs its team's agents there. Its plan is to keep them in a Solaria repository that each teammate clones and applies to their own OpenBot. Solaria has no provider for OpenBot, so today every teammate rebuilds every agent by hand.

OpenBot offers three ways in from outside the app:

- **Local scripts.** A local HTTP API that can't create agents. It only lists agents whose "Local scripts" setting is on, and that setting is off by default.
- **The Team API.** This is what OpenBot's mobile and web clients use. It runs over WebRTC through openbot.run's account service and its signalling server, and authenticates with a device sign-in and an Ed25519 handshake. A spike on 2026-12-02 built a Go client that did all of these on a real OpenBot 0.81.3: create an agent, write its instructions, add a routine and an MCP server limited to that agent, and delete them. It isn't a published interface. The protocol changes from release to release, with body encodings per protocol version and capability lists each request must send. Every apply would go through openbot.run, even to the desktop on the same machine. And openbot.run's terms say nothing about third-party clients.
- **Agent import.** In the app, a person chooses a `.zip` file with an `openbot-import.json` manifest. The format holds agents (name, title, description, avatar, skills, files, routines, memories) and channels. OpenBot documents it for moving agents in from other products, and it's stable enough that other products write it.

How should Solaria apply agents to OpenBot?

## Decision drivers

- A teammate who clones the repository gets the team's agents running in their OpenBot with as little work as possible.
- Solaria uses what OpenBot offers, not a private interface that can break on any release.
- Solaria stays a control plane (ADR 0002): it configures hosts and never runs agents.
- Secrets never reach rendered files or printed output, only their names (AGENTS.md conventions).
- Plans say what will change, including what Solaria can't do itself.

## Considered options

- A Team API client.
- Local scripts.
- Writing OpenBot's own files and database directly.
- An import file, plus the steps the import can't do, printed by `apply` (chosen).

## Decision outcome

Chosen option: "An import file, plus the steps the import can't do". It's the way in that OpenBot offers for agents. It works the same on the desktop and on a self-hosted server, and it needs no account, network path or protocol Solaria would have to track. The price is that a person uploads the file and follows a short list of steps, which Solaria writes for them.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata:
  name: my-openbot
spec:
  provider: openbot
  placement: app
  routines: [{ref: triage-queue}]
```

```text
$ solaria apply -t my-openbot
...
Apply complete: 2 created, 0 updated, 0 replaced, 0 deleted. State serial 1.

Finish in OpenBot (also in .solaria/openbot/my-openbot/1/STEPS.md):
  1. Import .solaria/openbot/my-openbot/1/import.zip: Import, Choose export file. It adds triager and reviewer, their skills and 1 routine.
  2. triager, Settings, Instructions: paste .solaria/openbot/my-openbot/1/triager/AGENTS.md.
  3. triager, Settings: provider Claude Code, model claude-sonnet-4-5.
  4. Settings, MCP servers, add "linear": HTTP, https://mcp.linear.app/mcp. Access: triager only. Sign in.
  ...
```

- **Provider and placement.** The provider is `openbot`, with one placement, `app`: the OpenBot app, whether on a desktop or on a self-hosted server.
- **The bundle.** Each apply that changes something writes `.solaria/openbot/<target>/<serial>/`, named by the state serial it produced. It holds:
  - `import.zip`, when there are agents to create;
  - `STEPS.md`, the numbered steps;
  - the files the steps refer to, such as `<agent>/AGENTS.md` and `<routine>.md`.
  `.solaria/` is already ignored by git. Each teammate's apply writes their own bundle.
- **What the import file carries.** One `import.zip` holds every agent the apply creates. For each agent it holds:
  - its name as the key and the name;
  - its description;
  - its skills, as `agents/<name>/skills/<skill>/` folders with their `SKILL.md`;
  - the routines the target lists for it.
  A routine becomes an OpenBot routine with a `custom` schedule whose expression is the routine's cron, plus its timezone, its task text as the instruction, and `active: true`. Title and avatar come from `spec.providers.openbot` when set. The manifest is written from the format's documentation and the fields OpenBot reads. No OpenBot code is copied (OpenBot is PolyForm Noncommercial).
- **What it can't carry, so becomes a step.**
  - **Instructions.** Files in an import land in the agent's `imported/` folder. The instructions are the `AGENTS.md` or `CLAUDE.md` at the workspace root, so the spike confirmed that an `AGENTS.md` in the import doesn't count as instructions. The step points at the rendered file to paste.
  - **Model.** The import has no provider or model. The step names the agent's preferred model.
  - **MCP servers.** These belong to the whole OpenBot, not to an agent, so each server gets one step:
    - its transport, address or command and arguments;
    - the names of its headers and environment variables, and which secret each one comes from, without values;
    - access limited to the target's agents that use it;
    - sign-in when the server declares MCP OAuth (ADR 0025).
  - **Routine options** under `spec.providers.openbot`, such as missed-run and limit policies, which the import doesn't read.
- **Later applies print only what changed.** The import only creates agents. Importing again makes a duplicate, which OpenBot asks about, and replacing an agent loses its chat history and memories. So once an agent exists, plan compares the desired definition with the one in state and makes one step per change, saying what to change and where. This covers:
  - new instructions to paste;
  - a new model;
  - a skill added, changed or removed, pointing at the rendered folder;
  - a routine added, changed or removed, with its schedule and task;
  - an MCP server added, changed or removed, or a change in which agents use it;
  - a description.
  Only new agents go in a new `import.zip`. Removing an agent from the target gives the step to delete it in OpenBot.
- **State.** The agent's host ID is its name in OpenBot, since Solaria never learns OpenBot's own ID. Apply records the entry once the bundle is written. Solaria can't tell whether the person followed the steps, and the docs say so. `solaria status` shows the path to the last bundle's `STEPS.md` for the target.
- **No refresh, no drift.** The provider can't read OpenBot. Read reports the object as it was applied, so changes made in the app never show as drift. Plan notes this for an `openbot` target.
- **Capabilities.** The provider declares only what the import and the steps can honour. Its capabilities leave out permissions, limits, output schemas, vaults, environments and run inputs, so an agent or target that uses them fails plan through the existing capability checks. The implementation settles the exact list.
- **Routines.** The provider implements `provider.RoutineHost`. A routine whose agent is created in the same apply goes in the import file. Any other routine becomes a step. This replaces the line in ADR 0024 that left OpenBot routines to a later ADR.
- **Digests and identity are unchanged.** Nothing here touches `resolve.Definition`.

### Consequences

- Good, because a teammate gets every agent, skill and routine from one file. What's left is a short list of steps that names every value they need.
- Good, because it relies on a format OpenBot documents and other products write, and on no account, network path or protocol.
- Good, because the same bundle works for the desktop and a self-hosted server.
- Bad, because applying isn't complete until a person finishes the steps, and Solaria can't check that they did.
- Bad, because Solaria can't see changes made in the app, so drift goes unnoticed and a later apply's steps assume the last applied state.
- Bad, because instructions, models and MCP servers need hand work on every change, which is where mistakes will happen.

### Confirmation

- Golden files for the manifest and `STEPS.md` of a project with agents, skills, routines and MCP servers, created, changed and removed (`go test ./internal/providers/openbot -update`).
- A testscript that applies to an `openbot` target and checks the printed steps and `solaria status`.
- Before this ADR is accepted, a generated `import.zip` is imported into a real OpenBot. The check confirms that the agents, skills and `custom` routines arrive as the manifest describes.

## Pros and cons of the options

### A Team API client

- Good, because the spike created, changed and deleted every part of an agent with no step in the app, and could read back for drift.
- Bad, because the interface is private, changes with each release, and has per-version encodings and capability lists to keep up with. A release can break apply for every adopter.
- Bad, because every apply goes through openbot.run, needs a device sign-in and needs the desktop published as a remote host, even on the same machine.
- Bad, because openbot.run's terms don't cover third-party clients.
- Bad, because it's 1,500 to 2,500 lines of WebRTC, signalling and authentication to own.

### Local scripts

- Good, because it's local and documented.
- Bad, because it can't create agents, and it only sees agents whose setting someone turned on by hand.

### Writing OpenBot's own files and database directly

- Good, because nothing would be left to do by hand.
- Bad, because those are internal formats that the app holds open while it runs, and a wrong write can corrupt a person's agents.

### An import file plus printed steps

- Good, because it uses the way in that OpenBot offers, and works offline.
- Bad, because part of every apply is manual, and Solaria can't verify it.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): Solaria configures hosts and never runs agents.
- [ADR 0006](0006-providers-and-placements.md): providers and placements.
- [ADR 0024](0024-routines.md): the Routine kind.
- [ADR 0025](0025-mcp-oauth-sign-in.md): MCP OAuth. In OpenBot, the person signs in in the app, so this provider prints the step instead of using `solaria mcp login`.
- If OpenBot later publishes an interface for creating and changing agents, a new ADR can replace the printed steps with calls, keeping the bundle as the fallback.

### Implementation notes (2026-12-02)

- **Engine hook.** A provider that implements `provider.Finisher` gets one `Finish` call after every step of an apply, also when a step failed, so the steps for what was applied always reach the person. Its `Handoff` (a title, the steps, and the file that holds them) is printed after the apply summary. Providers get the serial the apply writes as `provider.Options.NextSerial`.
- **Import entry point.** In the app, the import is in Server settings (the server menu, at the top of the sidebar), Import, Grok Bot, Choose export file. That choice reads any file in OpenBot's import format; the steps say so.
- **Agent fields.** `spec.providers.openbot` takes `title` only. The avatar is left out, since it would be an image file to carry.
- **Routine options** use OpenBot's own names and values: `limitPolicy` (`wait`, `skip`), `missedPolicy` (`skip`, `run-once`) and `runIn` (`chat`, `thread`). The import file doesn't read them, so each is a step.
- **Narrowing.** `allowTools` fails plan, since OpenBot gives an agent every tool of a server it may use. A Vault credential for an `env` variable fails too, since OpenBot agents have no variables of their own.
- **Status.** `solaria status` names the `STEPS.md` of each agent's last apply with steps, from the `steps` output of its binding.
- **Confirmed on a real OpenBot.** On 2026-12-02, a generated `import.zip` with one agent, one skill and a routine on a custom schedule imported cleanly into OpenBot 0.81.3 through Server settings, Import, Grok Bot.
