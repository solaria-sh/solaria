---
status: proposed
date: 2026-12-13
decision-makers: Renan Tarouco da Fonseca
---

# The `docker-agent` provider: Docker Agent in a container, with A2A endpoints

## Context and problem statement

Solaria's providers that run models from more than one vendor can't serve an agent, and the ones that serve can only run Anthropic models:

- `claude-agent-sdk` and `managed-agents` run `anthropic:` models only.
- `gitagent` runs any OpenAI-compatible model, but it has no A2A server, so it can't serve an Endpoint (ADR 0028). It also enforces no output schema.

Teams that route models through a gateway such as LiteLLM, to reach open-weight models on Fireworks or similar, need a runtime that takes those models and can also serve an agent over A2A. The [Docker Agent spike](../spikes/2026-11-docker-agent.md) ran Docker Agent by hand and found that it does both, with settings a provider can set and nothing added to the runtime.

What should a provider for Docker Agent build, and how does each part of an Agent map onto it?

## Decision drivers

- Models from any OpenAI-compatible gateway, with the gateway and its key on the Target and the model's name on the Agent.
- The recorded command and A2A endpoints from one definition, with the runtime serving each endpoint itself (ADR 0028).
- What plan promises, the runtime enforces: output schemas, read-only access and denied tools.
- Agents get their tools from their Environment, as on every other container placement (ADR 0007).
- Runs are hermetic: nothing outside the definition reaches the agent (ADR 0014).
- The runtime is pinned. Solaria renders its configuration and adds nothing to how it runs an agent, apart from the setup entrypoint every container provider gets (ADR 0022).

## Considered options

- Docker Agent, built into an image on the Solaria sandbox base.
- Docker Agent's official image, `docker/docker-agent`, as it is.
- Hermes Agent.
- A code-first framework with A2A built in, such as Google ADK or Strands Agents.

## Decision outcome

Chosen option: "Docker Agent, built into an image on the Solaria sandbox base", because the spike showed Docker Agent serves A2A, calls A2A agents, reaches OpenAI-compatible models and enforces an output schema, all from a YAML file Solaria can render, while the sandbox base gives agents the tools their Environment asks for.

### The provider

Name `docker-agent`, placement `docker`. Its capabilities:

| Capability | Value |
|---|---|
| Model providers | Any. `anthropic`, `openai` and `google` map to Docker Agent's own providers (UNVERIFIED); any other prefix names an OpenAI-compatible gateway the Target configures. |
| Fallback models | Yes: `fallback.models`, tried in order when the preferred model fails |
| MCP transports | stdio, streamable HTTP, SSE |
| Sandbox image | Yes |
| Local workspace | Yes, for the recorded command |
| Built-in tools | Docker Agent's own tool names, listed for the version Solaria pins (ADR 0023) |
| Setup | Yes: an entrypoint script runs the Environment's steps, then starts Docker Agent (ADR 0022) |
| Approvals | No: `permissions.ask` denies the tool, and plan warns |
| Output schema | Yes |
| Endpoints | `a2a` (ADR 0028) |
| Routines | None: Docker Agent has no scheduler, so plan fails for a target that lists routines (ADR 0024) |
| Destroy | Delete |

### Models and gateways

An Agent names its model as `<prefix>:<model>`, as everywhere else. A prefix Docker Agent doesn't know is a gateway the Target configures, which keeps the gateway's address out of the Agent and its digests:

```yaml
kind: Agent
spec:
  model: {preferred: litellm:glm-5p3}
---
kind: Target
spec:
  provider: docker-agent
  placement: docker
  providers:
    docker-agent:
      gateways:
        litellm: {baseURL: https://litellm.example.com/v1}   # apiType defaults to chat-completions
```

- Each gateway becomes a Docker Agent `providers` entry with `api_type: openai_chatcompletions` (or `openai_responses`), `base_url`, and `token_key: <PREFIX>_API_KEY`, the secret the run reads from the target's secret source, as `gitagent` does.
- A model whose prefix is neither a Docker Agent provider nor a configured gateway fails plan, naming the Agent, the model and the Target.

### How the definition maps

| Solaria | Docker Agent |
|---|---|
| `instructions` | `instruction`, the files joined |
| `model.preferred` | a `models` entry for the provider or gateway, which the agent's `model` names |
| `model.fallback` | a `models` entry each, listed in the agent's `fallback.models` |
| `model.effort` | not mapped yet; plan warns |
| `tools.builtin.docker-agent` | Docker Agent's own tool names, such as `read_file`, `search_files_content`, `write_file`, `edit_file` and `shell` (ADR 0023). The provider enables the toolset each one belongs to and narrows it to the listed tools with its `tools` list. A `filesystem` toolset with only read tools also gets `readonly: true`. |
| `tools.mcp` | an `mcp` toolset each: the remote when the server has one, else `npx` or `uvx` running the package |
| `allowTools` | the toolset's `tools` list, which hides the server's other tools from the agent |
| `permissions` | every tool the agent has goes in `permissions.allow`, and every tool in `ask.builtin.docker-agent` or `ask.mcp` in `permissions.deny`. Runs use `--safety restricted`, so anything else is denied without asking. |
| `skills` | each skill copied to the `skills` folder of Docker Agent's kit folder, `DOCKER_AGENT_KIT_DIR`, and listed in `skills`. With a kit folder set, Docker Agent reads skills from it only, never from the workspace or the home folder. |
| `limits.maxTurns` | `max_iterations` |
| `limits.timeout`, `maxTokens`, `maxBudgetUsd` | not enforced; plan warns |
| `output.schema` | `structured_output` with `mode: tool`. The spike found the default, native mode dropped once the agent has used a tool. |
| `vaults`, `secretRef` | the run's environment, by name; the rendered YAML names variables, never values |
| `telemetry` | not mapped yet; plan warns |
| identity | `SOLARIA_LOGICAL_ID`, `SOLARIA_TARGET`, `SOLARIA_SPEC_DIGEST` and `SOLARIA_RESOLVED_DIGEST` in the run's environment |

Setup steps (ADR 0022) run in an entrypoint script the provider writes into the image, which then `exec`s Docker Agent, as gitagent's does:

- A step's secrets reach only that step, and the script unsets them before Docker Agent starts.
- For the recorded command, the steps run before each run. For an endpoint, they run once, when its container starts (ADR 0028).
- A failing step prints an `error_setup` message, naming the step, and exits 2.
- The workspace is mounted `:ro` when it's read-only, so a read-only workspace with setup fails plan, as on gitagent.

Cloning the code an agent works on is such a step, so the agent doesn't spend turns on it. An agent can also pull code itself, with a Vault credential `for: {env: …}` and the tools its Environment installs.

### The image

The provider builds `solaria/<target>/<agent>:<id>` from a generated Dockerfile, as `claude-agent-sdk` does:

1. The sandbox stages every Solaria image shares: the Solaria sandbox base or the Environment's `spec.image`, then its packages (ADR 0007).
2. The Docker Agent binary, copied from Docker's official image, `docker/docker-agent:<version>@<digest>`. The digest is the image index's, which covers every platform, and Solaria pins it for each version it was tested with. The binary is static, so it runs on any base.
3. The rendered agent file, `<agent>.yaml`, and the skills, in `/opt/solaria/agent`, and the setup entrypoint: the only layers a card or setup change rebuilds. Docker Agent names an A2A server's Agent Card after the file, so the file takes the agent's name.
4. An unprivileged user, `agent`, with the fixed uid 10001, that the container runs as.

Docker Agent reads configuration and keys from its own folders, so the image sets `DOCKER_AGENT_CONFIG_DIR` to an empty folder it owns, `DOCKER_AGENT_DATA_DIR` to a writable one, `DOCKER_AGENT_KIT_DIR` to the folder with the skills, `DOCKER_AGENT_AUTO_INSTALL=false`, `DOCKER_AGENT_NO_SETUP=1` and `TELEMETRY_ENABLED=false`. Nothing outside the definition is read, even from an Environment's custom image.

### The recorded command

Apply records the command that runs one task, as every provider whose agents run where you start them does (ADR 0014). It stays the manual way to start an agent, with or without endpoints:

```
docker run --rm --platform linux/amd64 --memory 8g --volume {workspace}:/workspace \
  --env LITELLM_API_KEY … solaria/<target>/<agent>:<id> \
  run --exec --json --last --safety restricted /opt/solaria/agent/<agent>.yaml
```

- The task is the last argument. The invocation's `task` has no `flag`, which means exactly that. Docker Agent reads the task from stdin only when that argument is `-`, so the invocation doesn't offer stdin.
- `--json --last` prints only the answer, as one JSON value: an object when the agent has `output.schema`, a string otherwise. It isn't `solaria.sh/result/v1`, so the invocation has no `result`, as with `gitagent`. Its exit codes are UNVERIFIED.
- A read-only workspace is mounted `:ro`, and its `filesystem` toolset is `readonly: true`.

### Endpoints

The provider implements `EndpointHost` (ADR 0028). For each Endpoint the Target lists, apply starts a container, `solaria-<target>.<endpoint>`, from the agent's image, running its other entry point:

```
t="$TOKEN_SECRET"; unset TOKEN_SECRET; exec docker-agent serve a2a --listen <endpoint>:8082 --auth-token "$t" --agent <agent> --safety restricted /opt/solaria/agent/<agent>.yaml
```

- `--listen <endpoint>:8082` makes the card advertise the container's address on the target's network, where the endpoint's name is the container's alias. Listening on every address makes it advertise `localhost`, which other containers can't reach.
- `serve a2a` takes its token only as an argument. The container's command runs through `sh -c`, so the token, the value of the endpoint's `tokenSecret`, reaches the server from the container's environment, never from Solaria's arguments, and the shell unsets the variable before Docker Agent starts, so its tools don't inherit it. An agent with `shell` can still read the server's arguments, so the provider's page says to give an endpoint's agent no shell.
- Apply reads the token, the agent's secrets and its models' API keys from the target's secret source, and passes them through docker's environment. An agent whose MCP server needs an OAuth sign-in fails plan: a run reads the access token once, when it starts, and a server runs for days. So does a token secret the agent itself uses.
- The container mounts the workspace the target binds in `inputs.workspace.path`. Nobody starts an endpoint's server from a folder, so without one, plan fails.
- Docker Agent keeps each A2A `contextId`'s conversation in its data folder, in the container's own layer, so an apply that replaces the container forgets every conversation.
- CORS stays off, which Docker Agent does when `--cors-origin` is empty, so browsers can't call the endpoint from other pages.
- A read-only root filesystem is left to the integration test, which must show what Docker Agent writes outside its data folder.

Nothing is published on the machine. The network, drift and the rest of the endpoint's lifecycle follow ADR 0028.

### Settings

| Setting | Default | |
|---|---|---|
| `providers.docker-agent.version` | `1.163.0` | The Docker Agent version. A version Solaria has no digest for also needs `digest`. |
| `providers.docker-agent.digest` | the pinned digest | The sha256 digest of the `docker/docker-agent:<version>` image index, for a version Solaria doesn't know |
| `providers.docker-agent.platform` | `linux/amd64` | Or `linux/arm64` |
| `providers.docker-agent.gateways.<prefix>` | none | `baseURL` and `apiType` of an OpenAI-compatible gateway |

The binding records the runtime as `docker-agent@<version>`, which `status -a` shows. Changing the version plans an update although the digests stay the same.

### Drift and destroy

As on `claude-agent-sdk`'s `docker` placement: the host ID is the image repository and the version is the image ID, so a rebuilt or retagged image shows as drift. Endpoints add their containers (ADR 0028). Destroy removes containers, images and the build context.

### Consequences

- Good, because teams can run models from any OpenAI-compatible gateway, such as LiteLLM, with the gateway's address on the Target and the model's name in the digest.
- Good, because it's the first provider that serves Endpoints, so ADR 0028 has a runtime.
- Good, because output schemas, read-only workspaces and narrowed MCP tools are enforced by the runtime, not just asked for in the prompt.
- Good, because agents get their tools from their Environment, and the container doesn't run as root.
- Good, because setup steps prepare the workspace, such as a clone of the code under review, before the agent's first turn.
- Bad, because Docker Agent releases often, so each new version needs testing before Solaria pins it.
- Bad, because Docker Agent's A2A client can't call an endpoint that requires a token, so these agents can serve endpoints but not yet call them (see the spike).
- Bad, because an Agent Card can't carry the `resolvedDigest`: Docker Agent puts its own version there.
- Bad, because `limits.timeout` and token and cost budgets aren't enforced.
- Bad, because routines fail plan: Docker Agent has no scheduler.
- Bad, because a read-write workspace must be writable by the image's unprivileged user.

### Confirmation

- Golden tests of the rendered `agent.yaml`, the Dockerfile, the recorded invocation and the endpoint's `docker run` arguments, like `internal/providers/gitagent`.
- Validation and plan tests: a model with an unknown prefix, a routine on a target, an endpoint with a protocol other than `a2a`, a built-in tool name the provider doesn't list, limits that aren't enforced, a read-only workspace with setup, and `output.schema` rendered with `mode: tool`.
- Entrypoint tests: steps run in order, a failing step exits 2 with `error_setup`, and a step's secret is gone from Docker Agent's environment.
- The provider's tool list is checked against the tools Docker Agent's pinned version offers, as ADR 0023 requires of every provider.
- An opt-in integration test, under `SOLARIA_IT_DOCKER=1`, that runs the recorded command and an endpoint against a fake OpenAI-compatible server (`httptest`), so it needs no key. It checks the answer's schema, the card's advertised address, the token, a read-only root filesystem, and that nothing is written outside the data folder.
- Each item marked UNVERIFIED is settled by that test before this ADR is accepted.

## Pros and cons of the options

### Docker Agent on the Solaria sandbox base

- Good, because the spike verified what matters by hand: OpenAI-compatible models, A2A serving, calls between agents, tokens and output schemas.
- Good, because agents are YAML, so Solaria renders them as it renders `gitagent.yaml`.
- Good, because the sandbox base carries `git`, the runtimes MCP packages need, and the Environment's packages.
- Bad, because Solaria builds the image instead of reusing Docker's.

### Docker Agent's official image as it is

- Good, because there's nothing to build: the image is signed, versioned and runs as an unprivileged user.
- Bad, because it's a minimal Alpine with no `git`, `curl` or `ssh`, and no way to add an Environment's packages, so agents couldn't pull code or run stdio MCP packages.

### Hermes Agent

- Good, because it serves A2A and calls A2A agents.
- Bad, because it's built to keep state between runs: its agents keep memories and edit their own skills, which a digest can't describe.

### A code-first framework with A2A built in

- Good, because Google ADK and Strands Agents both serve A2A and reach LiteLLM.
- Bad, because their agents are programs, not files: ADK's YAML can't construct a LiteLLM model, so a provider would generate code that calls the framework.

## More information

- [The Docker Agent spike](../spikes/2026-11-docker-agent.md): what this ADR relies on, and what it leaves UNVERIFIED.
- [ADR 0006](0006-providers-and-placements.md): providers declare capabilities, and plan checks them.
- [ADR 0007](0007-portable-sandbox-is-packages.md): the sandbox base and Environments.
- [ADR 0014](0014-process-placement-and-claude-agent-sdk.md): hermetic runs and the invocation.
- [ADR 0019](0019-agent-output-schema.md): output schemas.
- [ADR 0022](0022-environment-setup-steps.md): setup steps, and gitagent's entrypoint, which this provider's follows.
- [ADR 0023](0023-provider-native-builtin-tools.md): built-in tools in each host's own names.
- [ADR 0024](0024-routines.md): routines, which this provider can't run.
- [ADR 0028](0028-a2a-endpoints.md): Endpoints, which this provider serves over A2A.
- Docker Agent: [repository](https://github.com/docker/docker-agent), [CLI reference](https://docker.github.io/docker-agent/features/cli/), [custom providers](https://docker.github.io/docker-agent/providers/custom/).
