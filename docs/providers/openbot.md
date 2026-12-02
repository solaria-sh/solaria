# `openbot` provider

The `openbot` provider applies agents to [OpenBot](https://openbot.run), a desktop app that also runs as a self-hosted server. OpenBot doesn't publish an interface for creating agents from outside the app, but it imports agents from a `.zip` file. So `apply` writes that file for the agents it creates and prints the steps the import can't do. You finish the apply in OpenBot by following them ([ADR 0026](../adr/0026-openbot-provider-import-file.md)).

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: mine}
spec:
  provider: openbot
  placement: app
  routines: [{ref: triage}]
```

The placement, `app`, is the OpenBot app, on a desktop or a self-hosted server. Each teammate applies to their own OpenBot.

**Needs:** nothing to run `plan` or `apply`. Finishing needs the OpenBot app.

## What apply does

Each apply that leaves something to do writes `.solaria/openbot/<target>/<serial>/`, named by the state serial it writes. In it:

- `import.zip`, when the apply creates agents. It holds each new agent's name, title, description and skills, and the routines the target runs on it.
- `STEPS.md`, the numbered steps. `apply` prints them too.
- The files the steps point at: each agent's `AGENTS.md` and each routine's task, under `routines/`.

The first apply of a target prints something like:

```text
Finish in OpenBot (also in .solaria/openbot/mine/1/STEPS.md):
  1. Import .solaria/openbot/mine/1/import.zip: in OpenBot, click the server name at the top of the sidebar, then Server settings, Import, Grok Bot, Choose export file. ...
  2. triager: in its settings, Instructions, replace everything with the contents of .solaria/openbot/mine/1/triager/AGENTS.md.
  3. triager: in its settings, Provider settings, choose the model claude-sonnet-5-5 from anthropic, with reasoning effort high.
  4. MCP server linear: if it isn't in OpenBot yet, add it in Settings, Connectors and MCP servers, Connect to a custom MCP: name linear; transport HTTP; address https://mcp.linear.app/mcp. Sign in to it when OpenBot asks. Then let triager use it.
```

The import goes through the Grok Bot choice because that choice reads any file in OpenBot's import format. If OpenBot asks about duplicate agents, an agent with the same name is already there. Cancel, rename or delete that agent, and import again.

Later applies don't import again: importing an agent twice makes a duplicate, and replacing one loses its chats and memories. They list one step for each change to an agent OpenBot already has:
- new instructions to paste;
- a new model;
- a description or title;
- a skill added, changed or removed;
- a routine added, changed, moved or removed;
- an MCP server the agent starts or stops using, or whose definition changed.

Only agents new to the target go in a new `import.zip`. Removing an agent from the target lists the step that deletes it.

Solaria records an apply in state when it writes the bundle. It can't tell whether you followed the steps, and it can't read OpenBot, so changes made in the app never show as drift. `solaria status -t <target> -a <agent>` names the `STEPS.md` of the agent's last apply with steps.

## How the definition maps

| Solaria | OpenBot |
|---|---|
| `metadata.name` | the agent's name, and how later steps name it |
| `description` | the agent's description, up to 2,000 characters |
| `spec.providers.openbot.title` | the agent's title, up to 120 characters |
| `instructions` | a step to paste them into the agent's Instructions. Files in an import land in the agent's `imported/` folder, which isn't where OpenBot reads instructions. Up to 32,000 characters. |
| `model.preferred`, `model.effort` | a step to choose them in the agent's Provider settings |
| `model.fallback` | ignored, with a warning |
| `skills` | skill folders in the import; a step for each later change |
| `tools.mcp` | a step to add each server, once for all the agents that use it, and to let those agents use it. A remote is used when it's streamable HTTP; otherwise `npx` or `uvx` runs the package over stdio. SSE-only servers fail plan. |
| `allowTools` | not supported: OpenBot gives an agent every tool of a server it may use, so plan fails |
| `secretRef`, and Vault credentials for an MCP server | named in the server's step, never written: "header Authorization: Bearer, a space, then the secret LINEAR_TOKEN" |
| A remote's `oauth`, or an `oauth` credential | the step says to sign in when OpenBot asks |
| Vault credentials for an `env` variable | not supported: OpenBot agents have no variables of their own, so plan fails |
| `tools.builtin`, `permissions.ask`, `limits` | OpenBot doesn't take them: the agent uses its provider's tools and OpenBot's approval rules. Plan warns where Solaria can't keep a promise. |
| `output.schema`, `workspace`, Environment `setup`, `image` or `isolation` | not supported; plan fails |

## Routines

A Routine becomes an OpenBot routine with a custom schedule: the cron expression, in the routine's timezone. Its task is the routine's instruction. A routine on an agent the apply creates goes in the import file. Any other routine is a step, with its task in `routines/<name>.md`.

OpenBot's own routine options go under the routine's `spec.providers.openbot`. Neither the import nor the routine form sets them, so each is a step:

| Field | Values | In OpenBot |
|---|---|---|
| `limitPolicy` | `wait`, `skip` | If the account is at its limit |
| `missedPolicy` | `skip`, `run-once` | If OpenBot was closed at the scheduled time |
| `runIn` | `chat`, `thread` | Run in a separate thread |

## Settings

`spec.providers.openbot` on an Agent takes `title`. On a Routine it takes the options above. Anything else fails validation.
