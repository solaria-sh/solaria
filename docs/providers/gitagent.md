# `gitagent` provider

The `gitagent` provider builds each agent into a container image that runs [gitagent](https://github.com/open-gitagent/gitagent) v3. The agent loop and its tools run in the same container, on your machine or wherever you run the image.

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: local-gitagent}
spec:
  provider: gitagent
  placement: docker
  environments: [{ref: tools}]
---
apiVersion: solaria.sh/v1alpha1
kind: Environment
metadata: {name: tools}
spec:
  packages: {apt: [ripgrep]}
```

**Needs:** the `docker` CLI with BuildKit (Docker Desktop, OrbStack, Colima and Podman's docker alias all work) for `apply`. `plan` needs nothing until there's state to refresh. Running the image needs the model provider's API key.

## What apply does

1. Renders the agent into gitagent's config layer, `/root/.gitagent` in the image: `gitagent.yaml` (model, fallbacks, limits, MCP servers), `prompts/rules.md` (the instructions, which follow gitagent's own system prompt) and `skills/`.
2. Generates a Dockerfile: gitagent compiled from a pinned commit, the [Solaria sandbox base](../concepts.md#the-sandbox) or the [Environment](../concepts.md#the-sandbox)'s `spec.image`, then its packages.
3. Builds `solaria/<target>/<agent>:<resolvedDigest[:12]>`, labeled with the logical ID and both digests, and removes the previous tag.
4. Records a `docker run` command in the state. `apply` prints it, and `solaria status -t <target> -a <agent>` shows it with the variables it needs; the task goes after it with `-p`. `status -o json` gives it as an `invocation` (see [Starting an agent](../concepts.md#starting-an-agent)).

The build context stays in `.solaria/gitagent/<target>/<agent>/` for inspection. The first build compiles gitagent and the sandbox base, which takes several minutes; later builds reuse Docker's cache.

## How the definition maps

| Solaria | gitagent |
|---|---|
| `model.preferred`, `model.fallback` | `model.preferred`, `model.fallback` |
| `model.effort` | ignored, with a warning: gitagent sets reasoning through its model profile |
| `tools.builtin.gitagent` | gitagent's own tools, as written ([ADR 0023](../adr/0023-provider-native-builtin-tools.md)): `apply_patch`, `exec`, `image_read`, `memory`, `plan`, `read_file`, `str_replace`, `subagent`, `workflow`, `write_file` and `write_stdin`. `skill` and `todo` are always on, so listing them changes nothing. gitagent has no file search or web tools; an agent searches through `exec`. |
| `tools.mcp` | `mcp_servers`. A remote is used when the server has one, so the agent reaches the same server it would on a cloud host; otherwise `npx` or `uvx` runs the package. |
| `allowTools` | `--allowed-tools` when every MCP ref lists `allowTools`, or `--disallowed-tools` for the built-ins the agent leaves out when none do. A mix can't be expressed, so plan fails. |
| `permissions.ask` | the tool is denied: nobody can approve during an unattended run |
| `limits` | `maxTurns` and `timeout` become `max_turns` and `timeout_s`. gitagent has no token or cost cap, so `maxTokens` and `maxBudgetUsd` aren't enforced; plan warns. |
| `output.schema` | not supported; plan fails |
| `secretRef` | `${NAME}` in `gitagent.yaml`; the run command passes the variable from the secret source |
| A remote's `oauth` | `Authorization: Bearer ${SOLARIA_MCP_OAUTH_<SERVER>}` in `gitagent.yaml`. The run command sets the variable with `solaria mcp token` and passes it with `--env` ([Signing in to MCP servers](../concepts.md#signing-in-to-mcp-servers)). |
| `telemetry` | `OTEL_*` variables in the run command. gitagent doesn't read `OTEL_RESOURCE_ATTRIBUTES` yet, so the identity and `resourceAttributes` set there don't reach its traces. |
| `workspace.access: read-only` | the workspace is mounted `:ro` |
| Environment `setup` | the image's entrypoint, `/usr/local/bin/solaria-setup`, runs each step with `sh -e` in `/workspace`, then starts gitagent. A step gets `PATH`, `HOME` and its own variables. Its secrets reach the container under their own names, and the entrypoint unsets those gitagent isn't given before it starts gitagent. A failed step exits 2 and names the step on stderr. The workspace is mounted `:ro` when the agent's is read-only, so setup with a read-only workspace fails plan. |
| identity | `SOLARIA_LOGICAL_ID`, `SOLARIA_TARGET`, `SOLARIA_SPEC_DIGEST` and `SOLARIA_RESOLVED_DIGEST` in the run command |

## Sandbox

- `packages` install in exec form: package names are arguments, never shell text, and a name starting with `-` fails plan.
- `resources.memory` becomes `docker run --memory`, 8 GiB by default.
- Docker can't enforce `network` host lists or `resources.disk`, so plan warns about them.
- `image` takes an image reference, or a Dockerfile path relative to the target's file, which is built first.

The run command mounts the folder it starts in at `/workspace`, or the folder the target binds in `inputs.workspace.path` ([The workspace](../concepts.md#the-workspace)).

## Settings

| Setting | Default | |
|---|---|---|
| `providers.gitagent.platform` | `linux/amd64` | The image platform. `linux/arm64` builds natively on Arm machines. gitagent cross-compiles on the build machine either way. |
| `providers.gitagent.commit` | `f4a309cd600b877177c17ac789e83bd7355d0383` | The gitagent commit to build, as a full 40-character hash. The default is the commit Solaria was tested with. |

The binding records the commit (output `gitagentCommit`, and runtime `gitagent@<commit>`, which `status -a` shows), since a model's results depend on the harness it runs in. Changing it plans an update although the agent's digests stay the same.

## Drift and destroy

The host ID is the image repository and the version is the image ID, so an image rebuilt or retagged outside Solaria shows as drift. Destroy removes the images.

## Limits

- Nothing on this host schedules runs, so a target that lists a [routine](../concepts.md#routines) fails plan.
- The image runs as root, with `HOME=/root`.
- gitagent can't run MCP packages other than npm and PyPI.
- A telemetry header that comes from a secret can't reach gitagent's exporter yet, so it's left out with a warning.
- [Vault](../concepts.md#credentials-and-vaults) credentials reach the container under their secret's name, so an `env` credential must name its variable after its secret, or plan fails.
- With `secrets.source: dotenv`, docker passes the whole file to the container, so vaults don't limit which secrets the agent sees; plan warns. Use `secrets.source: env` to scope them.
