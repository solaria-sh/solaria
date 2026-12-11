---
status: accepted
date: 2026-12-04
decision-makers: Renan Tarouco da Fonseca
---

# The `claude-code` provider writes agent files into a person's own Claude Code

## Context and problem statement

Many people at an adopter organization work in Claude Code itself, in the CLI or the desktop app. They run agents there: in an interactive session, in a terminal under tmux, or on Herdr ([the 2026-11 spike](../spikes/2026-11-herdr-and-openbot.md)). The team's plan is a shared agents repository that each person clones and applies to their own Claude Code.

Solaria's `claude-agent-sdk` provider (ADR 0014) doesn't do that. It renders a headless launcher bundle that runs one agent on the Agent SDK. That's a run command, not an agent a person can pick in their Claude Code.

Claude Code 2.1.332 has its own way to define agents: a **subagent file**, `agents/<name>.md`, in `~/.claude/` for every project on the machine or in a repository's `.claude/` for that repository. Its body is the system prompt. Its frontmatter carries:

- `tools` and `disallowedTools`, in Claude Code's own tool names;
- `model` and `effort`;
- `maxTurns`;
- `skills`, preloaded into the agent's context;
- `mcpServers`, either inline in the `.mcp.json` schema or as names of configured servers;
- `hooks`, `permissionMode`, `omitClaudeMd` and `initialPrompt`.

The same file runs as a subagent that another session hands work to, or as the main agent of a session (`claude --agent <name>`).

How should Solaria apply agents to a person's own Claude Code?

## Decision drivers

- A teammate who clones the shared repository gets its agents in their own Claude Code with one `apply`.
- Solaria writes what Claude Code documents, and nothing it keeps for itself.
- Solaria stays a control plane (ADR 0002). It configures the host and never starts a session.
- Solaria never touches a person's own agents, skills or settings.
- Secrets never reach rendered files or printed output, only their names.
- Plans say what will change. Here the files are local, so Solaria can also see what changed outside it.

## Considered options

- Agent files and skill folders (chosen).
- A plugin, installed from a marketplace Solaria writes.
- A launcher that starts `claude` with `--agents`, `--mcp-config` and `--settings` for each session.
- Editing Claude Code's own configuration: `~/.claude.json` and `settings.json`.

## Decision outcome

Chosen option: "Agent files and skill folders", because one documented file holds nearly the whole definition, including the agent's own MCP servers. Claude Code reads it with no install step, and Solaria can read it back.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata:
  name: mine
spec:
  provider: claude-code
  placement: user
```

```text
$ solaria apply -t mine
...
Apply complete: 1 created, 0 updated, 0 replaced, 0 deleted. State serial 1.
  Agent/reviewer: ~/.claude/agents/reviewer.md (sha256:3f9c1a0d2b7e)
    run: claude --agent reviewer
    export before starting claude: GITHUB_TOKEN
```

`~/.claude/agents/reviewer.md`:

```markdown
---
name: reviewer
description: Reviews pull requests against the team's checklist
model: claude-sonnet-5-5
effort: high
maxTurns: 40
tools: [Read, Grep, Glob, mcp__github__*]
skills: [review-checklist]
omitClaudeMd: true
mcpServers:
  - github:
      type: http
      url: https://api.githubcopilot.com/mcp/
      headers:
        Authorization: Bearer ${GITHUB_TOKEN}
---
You review pull requests. ...
```

- **Provider, not a placement.** Claude Code runs the agent loop, as the Agent SDK does, but what Solaria renders has nothing in common with the `claude-agent-sdk` bundle. Per ADR 0006, it's a provider of its own: `claude-code`.
- **Placements say where the files land.**
  - `user` writes to `~/.claude/`, or to `$CLAUDE_CONFIG_DIR` when that's set. The agents reach every project on the machine.
  - `project` writes to `.claude/` in the folder named by the Target's `spec.providers.claude-code.dir`. The folder defaults to the Solaria project, and the agents reach sessions started in it.

  Claude Code loads an inline MCP server from a project's agent file only after the person trusts that folder. From `~/.claude/agents/` it loads without asking. The docs say so.
- **What apply writes.**
  - One `agents/<name>.md` per agent.
  - One `skills/<skill>/` folder per skill.
  - Nothing else: no plugin, no `settings.json`, no `~/.claude.json`.
- **How the definition maps.**
  - Instructions: the body, with the instruction files joined.
  - `description`: the `description` field. Claude Code skips an agent file without one, so plan fails when it's empty.
  - `model.preferred`: `model`, with the `anthropic:` prefix dropped. Other model providers fail plan. `model.fallback` is ignored, with a warning.
  - `model.effort`: `effort`.
  - `limits.maxTurns`: `maxTurns`. Token and budget limits warn, through the existing limits check.
  - Built-in tools: from `tools.builtin.claude-code` (ADR 0023), checked against the names the `claude-agent-sdk` provider knows. The `tools` field also lists `mcp__<server>__*` for each MCP server the agent uses, or one `mcp__<server>__<tool>` entry per tool when `allowTools` narrows it.
  - MCP servers: inline in `mcpServers`, as `.mcp.json` entries. Streamable HTTP is preferred to SSE. Packages run through `npx` or `uvx` over stdio, as the `openbot` provider does.
  - Skills: folders, preloaded through `skills`.
  - `spec.providers.claude-code.claudeMd`: see below.
- **Solaria only touches what it wrote.** State records every file and folder apply writes. When a file or skill folder that apply would write already exists and isn't in state, plan fails and names it. The person renames or removes theirs, or renames the agent. Skills share one namespace across agents and scopes, so two agents in a target can share a skill folder only when their skills are identical; otherwise plan fails.
- **Drift is real.** Read hashes each file against what apply wrote. A hand edit shows as drift on the agent, and the next apply writes the file back. A deleted agent file means the agent is gone, so plan creates it again.
- **Secrets are `${VAR}` references.** Claude Code expands `${VAR}` in an MCP server's `command`, `args`, `env`, `url` and `headers`, from the environment the `claude` process started with.
  - A `secretRef`, or a Vault credential for an MCP server, becomes `${<secret name>}`.
  - Apply and `solaria status` list the variables to export before starting `claude`.
  - Solaria never reads their values on this provider. A target whose secret source is `dotenv` fails plan, since Claude Code won't read that file.
  - A Vault credential for an `env` variable fails plan too: a Claude Code agent has no variables of its own.
- **MCP OAuth is Claude Code's own.** A remote with `oauth`, or an `oauth` credential, is written without an `Authorization` header. The person signs in with `/mcp` when Claude Code asks. This is the "hosts with their own sign-in" path of ADR 0025, and plan notes it.
- **CLAUDE.md is left out by default.** Each agent file sets `omitClaudeMd: true`, so the person's user, project and local CLAUDE.md files don't mix into the agent, and it behaves the same for every teammate. `spec.providers.claude-code.claudeMd: true` on an Agent loads them, for a project agent that should follow its repository's conventions. Managed policy files load either way.
- **`permissions.ask` warns.** A subagent file has no list of tools to ask about. Approval comes from the person's own permission mode and settings, and a person is at the keyboard. Plan warns that the list isn't applied; it doesn't write hooks to emulate it.
- **Not supported, so plan fails:**
  - Routines (ADR 0024). Claude Code has no scheduler Solaria can write to. `/loop` lives inside one session. Desktop scheduled tasks are made in the app, which keeps their schedule. Cloud scheduled tasks belong to a claude.ai account. A per-person target would also run a team routine once per teammate.
  - Environments, a target workspace, run inputs and output schemas. The session runs where the person starts it, under their own sandbox settings.
- **Project files stay out of git.** On `project`, apply adds each file it writes to the repository's local exclude file (`git rev-parse --git-path info/exclude`, so worktrees work) and removes the entry on destroy. That file is never committed. Otherwise a teammate who commits Solaria's files would make every other teammate's plan fail on files it didn't write. Each person applies their own.
- **State is local.** A `claude-code` target writes into one person's Claude Code, so its state is theirs. A target that sets `spec.state` to a shared backend fails plan.
- **Solaria doesn't start sessions.** Apply records and prints the run line, `claude --agent <name>`, with `cd <dir> &&` first on `project`, and `solaria status` shows it. The agent also works as a subagent from any session in its scope. tmux, Herdr and the desktop app are callers (ADR 0002).
- **Destroy** deletes the files and folders the agent owns, and their exclude entries.
- **Digests and identity are unchanged.** Nothing here touches `resolve.Definition`. `tools.builtin.claude-code` and `spec.providers.claude-code` are keys of fields the definition already has.

### Consequences

- Good, because a teammate gets the team's agents in their own Claude Code with one apply. Each agent can be the main agent of a session or a subagent.
- Good, because the files are documented and local, so plan shows real drift, which `openbot` can't.
- Good, because each agent carries its own MCP servers, which don't load into every session the way `.mcp.json` servers do.
- Bad, because a person's settings, managed settings, plugins and permission mode still shape the agent. Solaria can't keep them out on an interactive host, and plan only warns where a field isn't applied.
- Bad, because secrets come from the shell that starts `claude`, so a person who forgets to export a variable gets a server that fails to connect.
- Bad, because a skill name can clash with a person's own skill, and plan fails until one is renamed.
- Bad, because Claude Code changes often. A frontmatter field can change meaning between releases, and the provider follows the version it was tested with.

### Confirmation

- Golden files for the agent file and skill folders of agents with instructions, a model, tools, narrowed and OAuth MCP servers, secrets and skills (`go test ./internal/providers/claudecode -update`).
- A testscript with `HOME` and `CLAUDE_CONFIG_DIR` pointing into the test directory. It applies to `user` and to `project` in a git repository, and checks:
  - the files, and the exclude entries;
  - the run line and the variables to export;
  - drift after a hand edit;
  - a clash with an existing file;
  - destroy.
- Before this ADR is accepted, an applied agent runs in a real Claude Code as `claude --agent <name>` and as a subagent. The check confirms that its inline MCP server connects with an exported secret and that `omitClaudeMd` keeps CLAUDE.md out.

## Pros and cons of the options

### Agent files and skill folders

- Good, because one documented file carries the agent, including its own MCP servers.
- Good, because Claude Code reads it at the next session, with no install step and no account.
- Bad, because skills share one namespace with the person's own.

### A plugin, installed from a marketplace Solaria writes

- Good, because a plugin namespaces its skills, and `claude plugin install --scope` installs it per user or per project.
- Bad, because Claude Code ignores `mcpServers`, `hooks` and `permissionMode` in a plugin's agents. MCP servers would move to the plugin's `.mcp.json`, which loads into every session, not only the agent's.
- Bad, because apply would run `claude plugin` commands and manage a marketplace, and every change needs a plugin update and a restart.

### A launcher that starts `claude` with flags for each session

- Good, because the session is hermetic: `--strict-mcp-config`, `--setting-sources` and `--bare` keep the person's configuration out.
- Bad, because it's the `claude-agent-sdk` provider again, through the CLI. The agent isn't in the person's Claude Code: it can't be a subagent, and the desktop app can't pick it.

### Editing `~/.claude.json` and `settings.json`

- Good, because MCP servers and settings could be shared across agents.
- Bad, because `~/.claude.json` is Claude Code's own state, written while it runs, and shared settings change every session, not only Solaria's agents.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): Solaria configures hosts and never runs agents.
- [ADR 0006](0006-providers-and-placements.md): providers and placements.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): the `claude-agent-sdk` provider and what Solaria can't keep out of a Claude Code process.
- [ADR 0023](0023-provider-native-builtin-tools.md): built-in tools in each host's own names.
- [ADR 0024](0024-routines.md): Routines, and hosts without a scheduler.
- [ADR 0025](0025-mcp-oauth-sign-in.md): MCP OAuth, and hosts with their own sign-in.
- Claude Code docs, read on 2026-12-02 against Claude Code 2.1.332:
  - [subagents](https://code.claude.com/docs/en/sub-agents);
  - [skills](https://code.claude.com/docs/en/skills);
  - [MCP](https://code.claude.com/docs/en/mcp), for `${VAR}` expansion;
  - [plugins reference](https://code.claude.com/docs/en/plugins-reference);
  - [scheduled tasks](https://code.claude.com/docs/en/scheduled-tasks) and [Desktop scheduled tasks](https://code.claude.com/docs/en/desktop-scheduled-tasks).
- Still to check in the implementation:
  - whether an empty `tools` list gives an agent no tools, or whether Claude Code reads it as "inherit";
  - the oldest Claude Code version the provider supports.

### Implementation notes (2026-12-03)

- **Tools.** Claude Code reads an empty `tools` list as every tool, and doesn't take `*` in `disallowedTools`. So an agent with no built-in or MCP tools gets every built-in tool it knows denied by name in `disallowedTools`, and plan warns that tools from the person's own MCP servers and plugins still reach it.
- **Secrets in a stdio server.** Claude Code doesn't expand `${VAR}` in an agent file's inline `env`: the server got the literal text, with the variable exported. A stdio server does inherit the environment `claude` starts with. So a variable named after its secret is left out of the file, and one under another name is set through `sh -c 'exec env "NAME=$SECRET" "$0" "$@"'`. This replaces `${VAR}` for packages. The person still exports the secret's name, as apply lists it.
- **Secrets in a remote's headers** are still written as `${SECRET}`, the whole header value, since a header's value is the secret (ADR 0016); the `Bearer` in the example above is the secret's own. Claude Code expands it, as a subagent and as `claude --agent`. With the variable unset it sends the literal `${SECRET}`, so the export apply lists matters.
- **Shared state** fails `validate`, not plan: the CLI opens a target's state backend before it asks any provider.
- **Status** records an invocation: `claude --agent <name>`, a task after `-p` or on stdin, the session's folder as the workspace, and the variables to export.
- **Checked against Claude Code 2.1.332**, on 2026-12-03, with an agent applied to `user` and to `project`:
  - from `~/.claude`, as a subagent and as `claude --agent`, the inline stdio server connected and `mcp__<server>__*` in `tools` granted its tools;
  - as a subagent, the skill was preloaded, `omitClaudeMd` kept the project's CLAUDE.md out, and `claudeMd: true` let it in. Claude Code's own description of `omitClaudeMd` says it applies when the agent runs as a subagent;
  - from a project folder the person hadn't trusted, Claude Code skipped the agent's MCP servers, as its docs say, also under `-p`.
  - on 2026-12-04, from `~/.claude`, an inline streamable HTTP server got the exported value of a `${SECRET}` header, as a subagent and as `claude --agent`.
- **Oldest version.** The provider is tested with Claude Code 2.1.332. It needs a version that reads inline `mcpServers` and `omitClaudeMd` in agent files; older versions weren't checked.

### Implementation notes (2026-12-11): routines, checked again

Plan used to say "claude-code has no scheduler", which read as a claim about Claude Code, and Claude Code has three. It now says the provider has no scheduler Solaria can write to, for every provider without `provider.RoutineHost`. The decision stands. The docs were read again on 2026-12-11, with Claude Code 2.1.332 installed: [scheduled tasks](https://code.claude.com/docs/en/scheduled-tasks), [Desktop scheduled tasks](https://code.claude.com/docs/en/desktop-scheduled-tasks) and [cloud scheduled tasks](https://code.claude.com/docs/en/routines).

- **`/loop` and the cron tools** are session-scoped: tasks fire only while that session runs, and recurring ones expire after 30 days. With feature-flag fetching off, a task kept across sessions is stored in the project's `.claude/scheduled_tasks.json`, a file the docs give no format for.
- **Desktop scheduled tasks** keep the name, description and prompt in `~/.claude/scheduled-tasks/<name>/SKILL.md`. The docs say the schedule, folder and enabled state aren't in that file. A task is made in the app's forms or by asking Claude in a local Desktop session, through tools only the app gives that session. Writing a `SKILL.md` makes no task. Runs fire only while the app is open and the computer awake.
- **Cloud scheduled tasks** belong to one claude.ai account and aren't shared with teammates. They're made on the web, in the app, or by talking it through with `/schedule` in a session. A custom cron expression is set in the edit dialog or with `/schedule update`, at most hourly, in UTC unless it starts with `CRON_TZ=`. The only documented API, `/fire` (research preview, `experimental-cc-routine-2026-04-01`), starts a task that exists; nothing creates, changes or deletes one.

So there's still no supported file or command that makes a Desktop or cloud scheduled task with a cron schedule. Writing the app's own store or driving `/schedule` would mean an undocumented format, or acting in a person's claude.ai account through a conversation, and neither can be planned, read back for drift or destroyed. Routines stay unsupported on `claude-code`.

Two things would reopen this: a documented schedule in a Desktop task's files, or an API that creates cloud tasks. A mapping would also have to settle the per-teammate problem. A `claude-code` target is one person's, so a routine it lists runs once for each teammate who applies, which suits a personal routine, such as a morning summary, but not a team's triage. It would need a way to mark a routine as per-person, with `validate` failing a team routine listed in a per-person target.
