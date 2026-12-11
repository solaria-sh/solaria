# `claude-code` provider

The `claude-code` provider applies agents to your own [Claude Code](https://code.claude.com/docs/en/overview), in the CLI or the desktop app. `apply` writes each agent as a [subagent file](https://code.claude.com/docs/en/sub-agents), `agents/<name>.md`, and its skills as skill folders. You can start a session with the agent as its main agent, `claude --agent <name>`, or hand work to it as a subagent from any session ([ADR 0027](../adr/0027-claude-code-provider-agent-files.md)).

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: mine}
spec:
  provider: claude-code
  placement: user
```

There are two placements:

- `user` writes to `~/.claude`, or to `$CLAUDE_CONFIG_DIR` when that's set. The agents reach every project on the machine.
- `project` writes to the `.claude` folder of the Target's `providers.claude-code.dir`, relative to the Target's file. It defaults to the Solaria project. The agents reach sessions started in that folder.

Each teammate applies to their own Claude Code, so a `claude-code` target keeps its state locally: `spec.state` fails `validate`.

**Needs:** nothing to run `plan` or `apply`. Running the agent needs Claude Code; it was tested with 2.1.332.

## What apply does

`apply` writes, for each agent:

- `agents/<name>.md`: the frontmatter, then the instructions as the body;
- `skills/<skill>/`: one folder per skill, copied from the project.

It writes nothing else: no plugin, no `settings.json` and no `~/.claude.json`. It prints how to start the agent and which variables to export first:

```console
$ solaria apply -t mine
...
  Agent/reviewer: ~/.claude/agents/reviewer.md (sha256:3f9c1a0d2b7e)
    run: claude --agent reviewer
    export before starting it: GITHUB_TOKEN
```

On `project`, the run line starts with `cd <folder> &&`. `solaria status -t mine -a reviewer` shows the same, with how to pass a task (`-p` or stdin) and the variables.

Solaria only touches what it wrote. When a file or skill folder that `apply` would write already exists and Solaria's state doesn't have it, `plan` fails and names it: move it away, or rename the agent or the skill. Two agents of a target can share a skill folder only when their skills are the same.

On `project`, `apply` also adds each file to the repository's local exclude file (`.git/info/exclude`, or the worktree's), so nobody commits it, and `destroy` takes the lines out again. Each person applies their own.

The files are local, so `plan` compares them with what `apply` wrote. A hand edit shows as a change made outside Solaria, and the next `apply` writes the file back. A deleted agent file means the agent is gone, so `plan` creates it again. `destroy` deletes the agent's files and skill folders, except a skill folder another agent still uses.

## How the definition maps

| Solaria | Agent file |
|---|---|
| `metadata.name` | `name`, and the file name |
| `description` | `description`. Claude Code skips an agent file without one, so `plan` fails when it's empty. |
| `instructions` | the body, the files joined by a blank line |
| `model.preferred` | `model`, without `anthropic:`. Other model providers fail `plan`. |
| `model.fallback` | ignored, with a warning |
| `model.effort` | `effort` |
| `limits.maxTurns` | `maxTurns`. The other limits aren't enforced, and `plan` warns. |
| `tools.builtin.claude-code` | `tools`, in Claude Code's names, which `validate` checks |
| `tools.mcp` | `mcpServers`, inline, and `tools` gets `mcp__<server>__*`, or `mcp__<server>__<tool>` for each tool `allowTools` names |
| `skills` | `skills`, which Claude Code preloads into the agent's context, and a folder for each |
| `spec.providers.claude-code.claudeMd` | `omitClaudeMd` is `true` unless this is `true` |
| `permissions.ask` | not applied: Claude Code asks for approval as your own permission settings say, and `plan` warns |
| `output.schema`, `workspace`, Environments, `inputs`, Routines | not supported; `plan` fails |

An agent with no tools at all gets every built-in tool denied by name in `disallowedTools`, because Claude Code reads an empty `tools` list as every tool. Tools from your own MCP servers and plugins still reach it, and `plan` warns.

Routines fail `plan` because Solaria can't write any of Claude Code's schedulers. `/loop` lasts as long as one session. A Desktop scheduled task keeps its prompt in `~/.claude/scheduled-tasks/<name>/SKILL.md`, but the app keeps its schedule, and only the app or Claude in a Desktop session can set it. A cloud scheduled task belongs to your claude.ai account and is made on the web, in the app or with `/schedule`. To run an agent on a schedule, list the routine in a [managed-agents](managed-agents.md#routines) or [openbot](openbot.md#routines) target, or make a Desktop scheduled task yourself whose prompt asks for the agent.

`omitClaudeMd` keeps your user, project and local `CLAUDE.md` files out of the agent, so it behaves the same for every teammate. Claude Code applies it when the agent runs as a subagent. Set `providers.claude-code.claudeMd: true` on an agent that should follow its repository's `CLAUDE.md`.

## MCP servers

Each server the agent uses goes in its file, so it starts only when the agent runs, not in every session. A streamable HTTP remote is used first, then an SSE one, then the first package, which `npx` or `uvx` runs over stdio.

Secrets never go in the file:

- A stdio server inherits the environment `claude` starts with. A variable named after its secret, such as `GITHUB_TOKEN` from `secretRef: GITHUB_TOKEN`, is left out of the file. A variable under another name is set by a shell from the secret's variable: `sh -c 'exec env "API_TOKEN=$FILES_TOKEN" "$0" "$@"' npx ...`.
- A remote's secret header is written as `${SECRET}`, the name of its secret, which Claude Code fills in from the environment. If the variable isn't set, the server gets the literal text `${SECRET}`.

Either way, export each variable `apply` lists before you start `claude`. A target whose secrets come from a dotenv file fails `plan`, since Claude Code won't read it, and so does a Vault credential for an `env` variable: a Claude Code agent has no variables of its own.

A remote that declares MCP OAuth is written without an `Authorization` header, and its `clientId` when it has one. Sign in with `/mcp` in Claude Code when it asks; `solaria mcp login` isn't used here.

On `project`, Claude Code starts an agent's MCP servers only after you've trusted the folder: run `claude` there once and accept the trust dialog. On `user` it starts them without asking.

## Settings

| Where | Field | |
|---|---|---|
| Target | `spec.providers.claude-code.dir` | The folder whose `.claude` the `project` placement writes, relative to the Target's file. Defaults to the Solaria project. |
| Agent | `spec.providers.claude-code.claudeMd` | `true` loads your `CLAUDE.md` files into the agent. Defaults to `false`. |

Anything else fails `plan`.
