---
status: accepted
date: 2026-11-08
decision-makers: Renan Tarouco da Fonseca
---

# Local agent loops: a hermetic `process` placement and the `claude-agent-sdk` provider

> [ADR 0020](0020-targets-and-environments.md) renamed the `Environment` kind this ADR calls an environment to `Target`, and moved its `sandbox` into the spec of a reusable `Environment` kind, so `sandbox.isolation` and the other `sandbox.*` fields below are now an Environment's `spec.*`.

## Context and problem statement

Many teams run agents on a local agent loop rather than on a hosted service: the Claude Agent SDK, or CLIs such as pi and OpenCode. Solaria's providers today build a container (`gitagent`) or call an API (`managed-agents`), so these teams can't use Solaria at all. Two questions follow from ADR 0006:

- Where does such a loop run? Often as a plain process on the developer's or CI machine, which needs a placement besides `docker`.
- What does `apply` produce for the Claude Agent SDK? Unlike gitagent, it's a library in TypeScript and Python, not a program with a config directory, so there is nothing to point at.

Whichever the answer, the run must be **hermetic**. A local process sees everything its user has: settings files, skills, plugins, `CLAUDE.md` and `AGENTS.md` up the directory tree, stored logins, and inherited `CLAUDE*` and `ANTHROPIC*` variables. Teams that run the SDK themselves report needing several fixes before none of that leaked in. A definition whose digest says one thing while the run picks up the user's own skills isn't the definition Solaria applied.

## Decision drivers

- What runs is exactly the definition the digests describe, on every machine (ADR 0008).
- Every caller gets isolation for free, rather than each one getting it right on its own.
- Solaria still never runs an agent loop (ADR 0002).
- The same card works on `process`, `docker` and Managed Agents, and host limits show at plan time.
- A pinned older version stays runnable while a newer one runs elsewhere (ADR 0013).

## Considered options

- A bundle per digest plus a launcher that Solaria generates.
- An options file only, loaded by each caller's own runner.
- Render arguments and settings for the `claude` CLI in headless mode instead of the SDK.

## Decision outcome

Chosen option: "A bundle per digest plus a launcher that Solaria generates", because Solaria then owns isolation in one place, and the loop still runs inside the SDK, not in Solaria.

### The `process` placement

A new placement for providers whose loop runs as a local process. Every run gets:

- **An empty environment plus an allowlist:** a minimal `PATH`, the variables the provider needs, and the secrets the environment declares, by name. Nothing else from the caller's environment reaches the loop. This is an allowlist, not a blocklist of known leaks, so a variable nobody thought of can't leak either.
  - `PATH` holds only the folders of the binaries the provider names (such as `npx`), the runtime's own folder and the system folders. A missing binary fails the run before it starts.
  - Locale, proxy and certificate variables pass through when set, as do the variables Windows programs need to start. They change how the machine reaches the network, not what the agent is.
  - Secret values come from the environment's dotenv file, or from the caller's environment for the `env` source. A missing secret fails the run before it starts.
- **A scratch `HOME`, config and temp directory,** created for the run and removed after it, so user-level settings, skills, plugins, stored logins and memory are never found. Every variable POSIX, XDG and Windows programs read for these points into it.
- **A package cache that persists across runs** (`npm_config_cache`, `UV_CACHE_DIR`, `PIP_CACHE_DIR`), so stdio MCP servers aren't downloaded on every run. It holds packages only, no configuration.
- **A working directory** that is the workspace the caller names (the current directory by default). Files in it are the agent's to work on, but the runtime is told not to load configuration from it or its parents.

Solaria never starts the process (ADR 0002), so the Go side only describes the isolation. A provider writes it into its bundle as `isolation.json`, and a prelude that every launcher runs first enforces it: `isolate.mjs` for Node, `isolate.py` for Python. A CLI runtime, such as pi or OpenCode later, gets a generated wrapper that does the same. Shared code, the preludes included, lives in `internal/providers/process/`, next to `internal/providers/container/`. The preludes parse dotenv files exactly as Solaria does, and a test runs both against the same file.

The guarantee has a documented limit. A machine can carry **managed settings** that every Claude Code process obeys, wherever it runs:
- `managed-settings.json`, `managed-settings.d/*.json` and `managed-mcp.json` in the system directory: `/Library/Application Support/ClaudeCode/` on macOS, `/etc/claude-code/` on Linux and WSL, `C:\Program Files\ClaudeCode\` on Windows. `managed-mcp.json` can add MCP servers to every run.
- A macOS configuration profile for `com.anthropic.claudecode`.
- A `Settings` value under `SOFTWARE\Policies\ClaudeCode` in the Windows `HKLM` or `HKCU` registry.

When a session authenticates with an organisation's credential, the server can push managed settings too. None of these can be turned off from inside the process. Plan warns about each source it finds on a `process` placement; server-managed settings can't be seen before a run. The `docker` placement doesn't see the host's files, so it's the answer when that matters.

The `process` placement can't enforce the sandbox either: plan warns that `sandbox.packages` aren't installed, that a limited `sandbox.network` isn't enforced, and that `sandbox.resources` aren't enforced. `sandbox.image` fails, as on every placement that isn't a container.

**Opt-in isolation** (added 2026-11-10, ADR 0017): an environment with `sandbox.isolation: srt` runs the launcher inside Anthropic's sandbox-runtime. The whole process tree shares one boundary: the SDK, its tools and stdio MCP servers. Writes are limited to the run's scratch folders and to the inputs the agent declares writable, and the network is limited to the model API plus `sandbox.network`. With isolation, `process` enforces a read-only workspace and the network; without it, nothing changes. srt runs on macOS and Linux; on Windows, plan fails when isolation is requested.

### The `claude-agent-sdk` provider

Placements: `process` and `docker`.

**Apply writes a bundle** per agent and environment under `.solaria/claude-agent-sdk/<env>/<agent>/<buildDigest[:12]>/`, gitignored like the rest of `.solaria/`. The build digest covers the `resolvedDigest`, the launcher language and the SDK version, since the last two aren't part of the definition. The bundle holds:

- `options.json`: the SDK options the definition maps to;
- the instructions, as one system prompt that replaces the SDK's preset;
- skills, as a local plugin directory (`plugin/skills/<name>/SKILL.md`), loaded through the SDK's `plugins` option, which works with every setting source off;
- the launcher, `launch.mjs` or `launch.py`;
- the SDK, installed at an exact version (`package.json` with its lock file, or a virtual environment). Package downloads are cached across bundles in `.solaria/claude-agent-sdk/.cache/`.

A successful apply removes the previous bundle, as `gitagent` removes the previous image tag.

**Launcher language:** TypeScript or Python, chosen per environment with `providers.claude-agent-sdk.runtime: node | python` (default `node`). Plan checks that the runtime is present: Node 18.14 or later, or Python 3.10 or later. Both SDK packages bundle the Claude Code binary, so nothing else needs installing.

**SDK version:** the provider pins a tested version of each package. An Environment can override it with `providers.claude-agent-sdk.version`. The binding records the SDK version used (outputs `sdkVersion` and `runtime`), because an eval measures a model inside a harness, and the harness version matters.

**What the launcher does on every run:**

1. Runs the prelude: creates the scratch directory, with `CLAUDE_CONFIG_DIR` inside it, and builds the child environment from `isolation.json`. It then replaces its own environment with that one, rather than relying on the SDK's `env` option to replace the inherited environment. The TypeScript SDK's `env` replaces the inherited environment, but the Python SDK's is merged over it, so both launchers clear their own environment before the SDK starts, and also pass the same environment as `env`.
2. Sets `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`, `CLAUDE_CODE_DISABLE_CLAUDE_MDS=1`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` and `ENABLE_CLAUDEAI_MCP_SERVERS=false` in the child environment.
3. Calls the SDK with `settingSources: []`, set explicitly. The SDK's default loads user, project and local settings, so leaving it out would load everything this ADR keeps out. It also passes a strict MCP config containing only the card's servers.
4. Reads the task from `-p "<task>"`, or from stdin when there's no `-p`.
5. Enforces `limits.timeout` by aborting the query, as the SDK has no timeout of its own.
6. Prints one JSON object on stdout: the SDK's result (`subtype`, `is_error`, `result`, `structured_output`, `usage`, `total_cost_usd`, `num_turns`, `session_id`, `stop_reason`, `errors`, `permission_denials`), plus `logicalId`, `resolvedDigest` and `sdkVersion`. It exits 1 when the result is an error, including a timeout, and 2 when the run couldn't start, and still prints an object in both cases.
7. Removes the scratch directories.

**How the definition maps** (details in `docs/providers/claude-agent-sdk.md` once it's built):

- `model.preferred` becomes `model`. `fallbackModel` takes a comma-separated chain, which Claude Code caps at three models, so the `fallback` entries become the chain, and plan warns when there are more than two.
- `tools.builtin` becomes `tools`, the exact list of built-in tools the agent sees. `allowedTools` approves those and the MCP tools in advance; on its own it doesn't restrict anything. Permission mode `dontAsk` denies every other call instead of asking.
- Tools under `permissions.ask` are denied in unattended runs, as on `gitagent`: left out of `tools` and `allowedTools`, and named in `disallowedTools`. The `Approvals` capability is false, so plan warns.
- `limits.maxTurns` becomes `maxTurns`.
- MCP servers go into the strict MCP config: stdio packages run through `npx` or `uvx`, remotes over streamable HTTP or SSE.
- Model providers other than `anthropic` fail at plan time.

**Run command:** apply records it as the `run` output and prints it, as `gitagent` does. On `process` it's `node <bundle>/launch.mjs`, or the bundle's own `venv` Python running `<bundle>/launch.py`, and the `secrets` output names the secrets it expects. On `docker` it's a `docker run` of an image built on the shared sandbox base (ADR 0007), with the same launcher and bundle inside and the workspace mounted at `/workspace`. The binding also records the command as an `invocation`, so a caller doesn't have to parse a shell string:

- `argv`: the command without the task. On `docker`, the mount is `{workspace}:/workspace`, and the caller replaces `{workspace}` with the folder's absolute path.
- `workspace`: `cwd` when the command runs in the workspace, `mount` when `argv` mounts it.
- `task`: how the task is given: `{"flag": "-p", "stdin": true}` for the launcher, which reads stdin when there's no `-p`.
- `env`: the variables read from the caller's environment, `ANTHROPIC_API_KEY` and, without a dotenv file, the secrets. `envFile`: the dotenv file, when there is one.
- `result`: `solaria.sh/result/v1`, the launcher's JSON on stdout.

The `run` string is `argv` quoted for a POSIX shell, with `"$PWD"` for `{workspace}`. `gitagent` records an invocation too, without `result`, since it prints its own output. Providers whose host runs the agent record none. Names only: the invocation never holds a secret's value.

`solaria status -e <env> -a <agent>` shows the command and what it needs, and `status -o json` prints a documented shape (environments, then agents with their digests, configuration status, `run` and `invocation`) instead of the state file, so callers never depend on the state format. Entries applied before the invocation existed show their `run` only, until the next apply.

**On `docker`:**

- The bundle's directory is the build context, with a generated `Dockerfile`: the sandbox stages, then the SDK installed at its exact version in `/opt/solaria/agent`, then the bundle, so a card change rebuilds only the last layer. The image is `solaria/<env>/<agent>:<id>`, labeled with the logical ID, both digests, the runtime and the SDK version. `providers.claude-agent-sdk.platform` picks `linux/amd64` (the default, as in the cloud sandbox) or `linux/arm64`, and is part of the build digest.
- `docker run` puts the secrets in the container's environment, with `--env-file` for the dotenv source and `--env NAME` otherwise, so `isolation.json` names no dotenv file there.
- The prelude would otherwise reduce `PATH` to the system folders and hide what `sandbox.packages` installed, so `isolation.json` gains a `path` list, which a placement that knows the machine fills: on `docker`, the sandbox base's `PATH`.
- Plan checks neither the runtime nor managed settings: the image brings its own runtime, and the container doesn't see the host's files. A `sandbox.image` must bring the runtime itself, and plan warns about what it needs.
- Refresh inspects the image, so its ID is the remote hash, as on `gitagent`.

**ADR 0002 still holds:** Solaria writes the bundle and the launcher, and records how to start them. The caller starts them, and the loop runs inside the SDK.

### Consequences

- Good, because isolation is written and tested once, and every caller of a binding gets it.
- Good, because a locked older version keeps its own bundle on disk until it's replaced, so two stages can run two versions.
- Good, because the launcher is Node or Python, so `process` works on macOS, Linux and Windows alike, with no shell wrapper.
- Good, because the result is one JSON object with a fixed shape, so a caller can read the answer and its cost without knowing the SDK.
- Bad, because Solaria now ships launcher code in two languages, and tests both.
- Bad, because apply installs packages, so it needs network access to npm or PyPI, and takes longer the first time.
- Bad, because managed settings on the machine, or pushed by an organisation's server, can't be isolated on `process`. Plan warns, and `docker` is the answer.
- Neutral: skills loaded as a plugin are named `<plugin>:<skill>` inside the run. The plugin is named after the agent so names stay readable.

### Confirmation

- Golden tests of the rendered bundle and launcher for both languages, like `internal/providers/gitagent`.
- An opt-in integration test, `SOLARIA_IT_CLAUDE_AGENT_SDK=1`, that plants each kind of leak and checks that none reaches the run:
  - a user `settings.json` with a hook;
  - a user skill and plugin;
  - a `CLAUDE.md` and `AGENTS.md` in the workspace and its parent;
  - `.mcp.json` in the workspace;
  - `CLAUDE_*` and `ANTHROPIC_*` variables in the caller's environment.

  The test reads the session's init message and checks its tools, skills and MCP servers against the card.
- Unit tests that run both preludes, when Node or Python is installed, with a caller environment full of leaks, and check that the run sees only allowlisted variables, that `HOME` and `CLAUDE_CONFIG_DIR` are in the scratch directory, and that cleanup removes it.
- A testscript of `status -a` and `status -o json` against a state that holds an invocation, and unit tests that the `run` string is the invocation's `argv` quoted.

## Pros and cons of the options

### An options file only

- Good, because Solaria ships no launcher code.
- Bad, because every caller writes its own runner and has to get isolation right on its own, which is exactly the work teams report getting wrong.
- Bad, because the result format differs per caller, so a definition can't be swapped between hosts without changing the caller.

### The `claude` CLI in headless mode

- Good, because there's no launcher: the binding is an argument list.
- Bad, because isolation then rests on CLI flags. Bare mode skips the most, but it has no SDK equivalent and its effect on managed settings isn't documented.
- Bad, because it isn't the surface teams build on when they embed Claude in their own programs, so a definition tested this way isn't tested the way it will run.

## More information

- [ADR 0002](0002-control-plane-not-agent-framework.md): Solaria never runs the loop.
- [ADR 0006](0006-providers-and-placements.md): providers and placements.
- [ADR 0007](0007-portable-sandbox-is-packages.md): the sandbox base the `docker` image builds on.
- [ADR 0013](0013-lock-file-pins-digests.md): the lock file that keeps an older version pinned.
- Claude Agent SDK: [options (TypeScript)](https://code.claude.com/docs/en/agent-sdk/typescript), [options (Python)](https://code.claude.com/docs/en/agent-sdk/python), [what `settingSources` controls and what it doesn't](https://code.claude.com/docs/en/agent-sdk/claude-code-features), [plugins](https://code.claude.com/docs/en/agent-sdk/plugins), [secure deployment](https://code.claude.com/docs/en/agent-sdk/secure-deployment).
- Claude Code: [managed settings](https://code.claude.com/docs/en/managed-settings), [environment variables](https://code.claude.com/docs/en/env-vars).
- Verified 2026-12-01 (accepted 2026-11-10 without it): the scratch directories also move the Anthropic profile directory (`~/.config/anthropic`). Claude Code 2.1.332 and anthropic-sdk-go v2.9.0 look for it in `ANTHROPIC_CONFIG_DIR`, then on Windows `APPDATA` or `USERPROFILE`, then `XDG_CONFIG_HOME`, then `HOME`. The scratch directories replace every fallback, and neither `ANTHROPIC_CONFIG_DIR` nor `ANTHROPIC_PROFILE` is passed. In a manual check, `claude auth status` found a sign-in through a test profile and through the maintainer's real home, and found none in the environment the prelude built from the same caller. `TestPreludeIsolates` now sets both variables and every fallback in the caller, and fails if the directory the run would use is outside its scratch. The Python SDK merging `env` over `os.environ`, and the result message's fields, are now documented.
