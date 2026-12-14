---
status: proposed
date: 2026-12-11
decision-makers: Renan Tarouco da Fonseca
---

# The `hermes` provider installs each agent as a Hermes agent distribution

## Context and problem statement

An adopter organization wants its agents in [Hermes Agent](https://hermes-agent.nousresearch.com/docs), Nous Research's open-source agent (MIT). At first each person runs Hermes on their own machine. Later a shared machine may run the agents for the team, scheduled runs included.

Hermes (docs and source read on 2026-12-11, source commit `1b46f096`) keeps each agent in its own home, `~/.hermes/profiles/<name>/`. Hermes used to call these profiles, and its CLI still manages them with `hermes profile`. Each home holds:

- `SOUL.md`, the agent's identity and the first part of its system prompt;
- `config.yaml`:
  - the model and provider;
  - reasoning effort;
  - MCP servers under `mcp_servers`;
  - toolsets per platform;
  - the person's own settings;
- `.env`, the agent's secrets;
- `skills/<name>/SKILL.md`, in the same Agent Skills format as Claude Code;
- `cron/jobs.json`, the agent's scheduled jobs;
- memory, sessions and a state database.

Hermes also has a sharing format, the **agent distribution**. It's a folder or git repository with:

- `distribution.yaml`, a manifest with a name, version, description and the environment variables the agent needs;
- `SOUL.md`;
- `config.yaml`;
- `skills/`;
- `cron/jobs.json`.

The commands work like this:

- **Install:** `hermes profile install <git URL or folder> --name <agent>` copies a distribution into an agent's home and writes `.env.EXAMPLE` with the variables to fill in.
- **Update:** `hermes profile update <agent>` replaces `SOUL.md`, merges skills by folder and merges cron jobs by ID, and new jobs arrive paused. It never touches memory, sessions, logins or `.env`.
- **`config.yaml`:** an update keeps the whole file unless it's given `--force-config`.

Claude subscriptions mostly can't pay for Hermes. Its Anthropic sign-in bills only the extra usage credits a Claude Max plan buys, and Claude Pro can't use it. Otherwise a person needs an Anthropic API key or another provider, such as Nous Portal or OpenRouter, so the model is each person's choice.

How should Solaria apply agents to Hermes?

## Decision drivers

- A teammate who clones the shared agents repository gets its agents in their own Hermes with one `apply`. The same definition can later run on a shared machine.
- Solaria uses what Hermes documents for installing and updating an agent. It never edits Hermes's runtime state.
- A person's memory, sessions, logins and `.env` survive every apply.
- The model belongs to the person, because what pays for it differs from person to person.
- Routines run where the target lists them and never twice by accident.
- Solaria stays a control plane (ADR 0002). It configures Hermes and never starts a session or a gateway.
- Secrets never reach rendered files or printed output, only their names.

## Considered options

- A distribution folder per agent, installed with Hermes's own installer (chosen).
- Writing each agent's files straight into its Hermes home.
- One distribution repository per agent, which people install with Hermes alone.

## Decision outcome

Chosen option: "A distribution folder per agent, installed with Hermes's own installer", because Hermes already knows which files are the author's and which are the person's. Its installer keeps memory, sessions and secrets, and pauses new jobs. Solaria only has to render the folder and settle the one file the installer can't merge, `config.yaml`.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata:
  name: mine
spec:
  provider: hermes
  placement: home
```

- **Placement `home`.** This is the Hermes home of the person who runs apply: `$HERMES_HOME` when it's set, otherwise `~/.hermes`. On a shared machine it's that machine's Hermes home. The same target kind covers both cases.
- **One agent, one Hermes agent,** named after the agent. Apply renders a distribution into `.solaria/hermes/<target>/<agent>/`. For a new agent it runs `hermes profile install <folder> --name <agent> --yes`. For a changed one it runs `hermes profile update <agent> --force-config`. Destroy runs `hermes profile delete <agent> --yes`.
- **What the distribution holds:**
  - `distribution.yaml`:
    - name;
    - `version`, the first 12 hex digits of the agent's digest;
    - description;
    - `env_requires`, one entry for each secret name;
  - `SOUL.md`: the instructions, with the instruction files joined.
  - `skills/<skill>/`: one folder per skill.
  - `config.yaml`, merged as below.
  - `cron/jobs.json`: the routines, as below.
- **`config.yaml` is merged, then forced.**
  - **What Solaria owns:**
    - `mcp_servers`;
    - the toolsets that `tools.builtin.hermes` names;
    - `agent.reasoning_effort`.
  - **Merging:** apply reads the installed `config.yaml`, replaces only those keys, writes the result into the rendered folder, and updates with `--force-config`. The person's model, provider and every other setting carry over.
  - **Planning:** plan diffs only Solaria's keys.
  - **First install:** a new agent's `config.yaml` takes its `model` block from the person's default Hermes home, so the agent starts on the model they already use.
- **How the definition maps.**
  - `description`: the manifest's description.
  - `model.preferred` and `model.fallback`: not written. Plan warns that Hermes uses the model the person picks with `hermes -p <agent> model`.
  - `effort`: `agent.reasoning_effort`.
  - `tools.builtin.hermes`: Hermes toolsets such as `terminal`, `file` and `web`, in Hermes's own names (ADR 0023), checked against the toolsets Hermes lists.
  - **MCP servers:** each becomes an entry in `mcp_servers`.
    - A package gets `command` and `args`.
    - A remote gets `url` and `headers`, with `${SECRET}` for a secret header. Hermes expands `${VAR}` in `command`, `args`, `url` and `headers` from the agent's `.env` and environment.
    - A server with `oauth: {}` (ADR 0025) gets `auth: oauth`. Hermes keeps its tokens per agent in `mcp-tokens/`, so apply prints `hermes -p <agent> mcp login <server>` instead of `solaria mcp login`.
    - A server's tool list becomes `tools.include`.
  - **Secrets:** only their names, in `env_requires`. Hermes writes `.env.EXAMPLE`, and the person fills in the agent's `.env`. Solaria never writes `.env`.
- **Routines (ADR 0024).** The provider implements `provider.RoutineHost`. Each routine becomes a job in the distribution's `cron/jobs.json`:
  - `id`: `solaria-<routine>`;
  - `name`: the routine's name;
  - `prompt`: its task;
  - `schedule`: its cron expression;
  - `timezone`: its time zone;
  - `deliver` and `workdir`: from `spec.providers.hermes`, defaulting to `local` and no working folder.

  Hermes installs new jobs paused and keeps a job's paused or enabled choice on update. So a routine runs only once someone resumes it with `hermes -p <agent> cron resume solaria-<routine>`, which apply prints, and only while that agent's gateway is running. A per-person target simply lists no routines. A shared machine's target lists them, and the person who runs it resumes each job once.

  Removing a routine from a target removes its job with `hermes -p <agent> cron remove`, because an update merges jobs and doesn't delete them.
- **State is local,** as for `claude-code` (ADR 0027): a Hermes home belongs to one machine. A target that sets `spec.state` to a shared backend fails plan.
- **Solaria doesn't start sessions or gateways.** Apply records and prints the run line, `hermes -p <agent> chat`, and `solaria status` shows it. When a target lists routines, apply also prints `hermes -p <agent> gateway start`.
- **Refresh** reads back:
  - `SOUL.md`;
  - the skill folders Solaria wrote;
  - Solaria's keys in `config.yaml`;
  - the definitions of the `solaria-` jobs, but not whether each is paused or enabled.

  A difference shows up in the plan as a change made outside Solaria.
- **Digests and identity are unchanged.** Nothing here touches `resolve.Definition`. `tools.builtin.hermes` and `spec.providers.hermes` are keys of fields the definition already has.

### Consequences

- Good, because Hermes's own installer decides what's the author's and what's the person's. Memory, sessions, logins and `.env` are never Solaria's to keep safe.
- Good, because Hermes can schedule routines, which Claude Code can't (ADR 0027). Paused arrival keeps a per-person target from running a team routine once per teammate.
- Good, because the same target works on a person's machine and on a shared one.
- Bad, because most people pay for Claude with a subscription Hermes can't use, so each person needs an API key or another provider. Solaria leaves the choice to them and can't check it.
- Bad, because a person can still change a key Solaria owns in `config.yaml`, and the next apply puts it back. Plan shows the change.
- Bad, because destroy deletes the whole Hermes agent, including its memory and sessions. Plan must say so.
- Bad, because routines run only while a gateway is up, which Solaria doesn't start.
- Bad, because Hermes changes fast (its example config is at version 57), and the provider follows the version it was tested with.

### Confirmation

- Golden files for the rendered distribution and the merged `config.yaml`.
- Testscripts that run apply, update and destroy against a fake `hermes` on `PATH` that records its arguments.
- An opt-in integration test, `SOLARIA_IT_HERMES=1`, that installs, updates and deletes an agent in a scratch `HERMES_HOME` with a real Hermes.

## Pros and cons of the options

### A distribution folder per agent, installed with Hermes's own installer

- Good, because it uses the documented install and update path, which merges skills and jobs and pauses new jobs.
- Good, because a person's data is outside what Solaria writes.
- Bad, because `config.yaml` is all or nothing in an update, so Solaria has to merge it itself.

### Writing each agent's files straight into its Hermes home

- Good, because Solaria would control every file and could edit single keys.
- Bad, because Solaria would have to know which of a home's files are runtime state: locks, ledgers, caches and credential stores. It would also have to pause new jobs and merge `jobs.json` the way Hermes does, and both change between Hermes releases.

### One distribution repository per agent, which people install with Hermes alone

- Good, because a teammate wouldn't need Solaria, only git and Hermes.
- Bad, because Hermes installs one agent per repository, with no subfolder install, so ten agents would mean ten repositories to keep in step.
- Bad, because an update keeps the person's `config.yaml`, so changes to MCP servers, tools or effort wouldn't reach them.
- Bad, because the output would be repositories, which Solaria doesn't manage. A team can still publish the folders apply renders.

## More information

- Hermes docs: [configuration](https://hermes-agent.nousresearch.com/docs/user-guide/configuration/), [running multiple agents](https://hermesagent.com/docs/user-guide/profiles), [agent distributions](https://hermesagent.com/docs/user-guide/profile-distributions), [MCP](https://hermes-agent.nousresearch.com/docs/user-guide/features/mcp/), [scheduled tasks](https://hermesagent.com/docs/user-guide/features/cron), [skills](https://hermes-agent.nousresearch.com/docs/user-guide/features/skills/), [SOUL.md](https://hermesagent.com/docs/user-guide/features/personality) and [context files](https://hermesagent.com/docs/user-guide/features/context-files).
- Related ADRs: 0002 (control plane), 0016 (secrets), 0023 (built-in tools per host), 0024 (routines), 0025 (MCP OAuth), 0027 (`claude-code`, the same per-person shape).
- **Still to check in the implementation:**
  - whether a stdio server's `env` expands `${VAR}`, or the server inherits the agent's `.env`;
  - which platform keys of `platform_toolsets` a CLI session and a cron run read;
  - whether `profile install` already copies the default agent's model when the distribution's `config.yaml` has none;
  - how much of `SOUL.md` Hermes keeps before it truncates;
  - whether `profile delete` and `cron remove` take a flag that skips their prompts;
  - the oldest Hermes version the provider supports, for `hermes_requires`.
