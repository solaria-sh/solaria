# Concepts

Solaria plans and applies agent definitions to hosts, the way Terraform plans and applies infrastructure. This page explains the pieces. The decisions behind them are in the [ADRs](adr/), and every field of each resource is on its own page: [Agent](resources/agent.md), [Target](resources/target.md) and [McpServer](resources/mcp-server.md).

## Agents are to targets what services are to clusters

If you've deployed microservices to Kubernetes, you already know the shape of Solaria. A team runs many services, each declared in its own manifest. `kubectl apply` sends the manifests to a cluster, and the cluster runs them side by side. Solaria does the same for agents: each agent is declared in its own Agent resource, `solaria apply` sends them to a target, and the host behind that target runs them side by side.

<figure class="analogy"><svg viewBox="0 0 320 316" role="img" aria-labelledby="an-k8s"><title id="an-k8s">Microservices on Kubernetes: 4 manifests, sent with kubectl apply, run side by side in cluster prod.</title><text class="an-title" x="160" y="18" text-anchor="middle">Microservices on Kubernetes</text><path class="an-file" d="M122 34h18l8 8v28h-26z"/><path class="an-fold" d="M140 34v8h8"/><path class="an-file" d="M147 34h18l8 8v28h-26z"/><path class="an-fold" d="M165 34v8h8"/><path class="an-file" d="M172 34h18l8 8v28h-26z"/><path class="an-fold" d="M190 34v8h8"/><text class="an-label" x="160" y="90" text-anchor="middle">4 manifests</text><path class="an-arrow" d="M160 100v26"/><path class="an-head" d="M154.5 121l5.5 7 5.5-7"/><text class="an-cmd" x="172" y="118">kubectl apply</text><rect class="an-place" x="16" y="136" width="288" height="146" rx="6"/><text class="an-label" x="30" y="157">cluster prod</text><rect class="an-svc" x="36" y="170" width="116" height="42" rx="3"/><text class="an-name" x="94" y="195" text-anchor="middle">checkout</text><rect class="an-svc" x="168" y="170" width="116" height="42" rx="3"/><text class="an-name" x="226" y="195" text-anchor="middle">payments</text><rect class="an-svc" x="36" y="224" width="116" height="42" rx="3"/><text class="an-name" x="94" y="249" text-anchor="middle">search</text><rect class="an-svc" x="168" y="224" width="116" height="42" rx="3"/><text class="an-name" x="226" y="249" text-anchor="middle">inventory</text><text class="an-label" x="160" y="306" text-anchor="middle">the cluster runs the containers</text></svg><svg viewBox="0 0 320 316" role="img" aria-labelledby="an-sol"><title id="an-sol">Agents with Solaria: 4 Agent resources, sent with solaria apply, run side by side in target ma-cloud.</title><text class="an-title" x="160" y="18" text-anchor="middle">Agents with Solaria</text><path class="an-file" d="M122 34h18l8 8v28h-26z"/><path class="an-fold" d="M140 34v8h8"/><path class="an-file" d="M147 34h18l8 8v28h-26z"/><path class="an-fold" d="M165 34v8h8"/><path class="an-file" d="M172 34h18l8 8v28h-26z"/><path class="an-fold" d="M190 34v8h8"/><text class="an-label" x="160" y="90" text-anchor="middle">4 Agent resources</text><path class="an-arrow" d="M160 100v26"/><path class="an-head" d="M154.5 121l5.5 7 5.5-7"/><text class="an-cmd" x="172" y="118">solaria apply</text><rect class="an-place" x="16" y="136" width="288" height="146" rx="6"/><text class="an-label" x="30" y="157">target ma-cloud</text><rect class="an-agent" x="36" y="170" width="116" height="42" rx="3"/><text class="an-name" x="94" y="195" text-anchor="middle">reviewer</text><rect class="an-agent" x="168" y="170" width="116" height="42" rx="3"/><text class="an-name" x="226" y="195" text-anchor="middle">triage</text><rect class="an-agent" x="36" y="224" width="116" height="42" rx="3"/><text class="an-name" x="94" y="249" text-anchor="middle">docs-writer</text><rect class="an-agent" x="168" y="224" width="116" height="42" rx="3"/><text class="an-name" x="226" y="249" text-anchor="middle">release-notes</text><text class="an-label" x="160" y="306" text-anchor="middle">the host runs the agent loops</text></svg><figcaption>The same shape: many workloads, each declared in its own YAML, applied into one enclosed place that runs them.</figcaption></figure>

| Kubernetes | Solaria |
|---|---|
| A manifest for each service | An [Agent](resources/agent.md) for each agent |
| A cluster, or a namespace in one | A [Target](resources/target.md) |
| A base image several services build on | An [Environment](resources/environment.md) that targets give their agents |
| A Service other workloads reach by name | An [McpServer](resources/mcp-server.md) that agents refer to with `ref:` |
| The same manifests on a cluster on your laptop or on a managed one in the cloud | The same Agent on `gitagent` in Docker or on Managed Agents in the cloud |
| An overlay per cluster, such as Kustomize | `spec.overrides` on the Target |
| An image digest | `resolvedDigest` |
| `kubectl diff`, then `kubectl apply` | `solaria plan`, then `solaria apply` |

The analogy stops at two points. Kubernetes runs a controller that reconciles all the time; Solaria reconciles only when you run `plan` and `apply`, and keeps what it deployed in a state file, the way Terraform does. And Solaria is closer to `kubectl` than to the cluster: it never runs an agent itself. The host does.

## Resources

A Solaria project is a folder of YAML files. Each document in them is a resource with `apiVersion: solaria.sh/v1alpha1`, a `kind`, `metadata.name` and a `spec`. Solaria reads every `.yaml` and `.yml` file under the folder, except in hidden folders, `node_modules`, `vendor` and `testdata`.

There are six kinds:

- **Agent**: what the agent is, whatever target runs it. Its instructions (Markdown files), model, [built-in tools](#built-in-tools) in each host's own names, MCP servers, [Agent Skills](https://agentskills.io), permissions and limits, whether it may change its [workspace](#the-workspace), and optionally the JSON its answer must match (see [Structured answers](#structured-answers)).
- **McpServer**: an MCP server, in the shape of the [MCP Registry's `server.json`](https://github.com/modelcontextprotocol/registry): `packages` that run locally over stdio (npm, PyPI), `remotes` reached over HTTP, or both. Agents refer to servers by name with `ref:`, and can narrow them with `allowTools`.
- **Target**: where agents run. It names a provider and a placement, and holds everything about the place rather than the agent: which Environments its agents get, the folder their runs work on, the values of their Environments' [setup steps](#setup-steps), the secret source, telemetry, per-agent overrides and host settings.
- **Environment**: a sandbox, declared once and reused: the packages, network, resources and isolation the agent's tools run with, and the steps that prepare the workspace before a run. Targets give Environments to their agents. See [The sandbox](#the-sandbox).
- **Vault**: credentials an agent may use, each naming a secret and what it unlocks. Agents list the vaults they use in `spec.vaults`. See [Credentials and vaults](#credentials-and-vaults).
- **Routine**: a task that runs an agent on a schedule, in the targets that list it. See [Routines](#routines).

CI/CD tools call a target an environment, as in dev, staging and prod. Solaria says target, and keeps "environment" for the sandbox, which is what hosts mean by it: a Managed Agents environment is the sandbox template a session starts in ([ADR 0020](adr/0020-targets-and-environments.md)).

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: ma-cloud}
spec:
  provider: managed-agents
  placement: cloud
  environments: [{ref: review}]
  overrides:
    reviewer:
      model: {preferred: anthropic:claude-haiku-5-5}
---
apiVersion: solaria.sh/v1alpha1
kind: Environment
metadata: {name: review}
spec:
  packages: {apt: [ripgrep]}
  network: {mode: limited, allow: [github.com], packageManagers: true}
```

Besides `name`, `metadata` takes `labels`, for selectors, and `annotations`, for notes about how a resource is operated rather than what it is: an agent's owner, its trigger, the gate it passes before promotion, the metric it's judged by. Annotation values are any text. Solaria never reads them: they're left out of the digests and never sent to a host, so changing one changes nothing deployed. `solaria status -o json` shows each agent's.

```yaml
metadata:
  name: reviewer
  labels: {team: platform}
  annotations:
    owner: platform-team
    trigger: every pull request, after CI
```

A target receives every agent, or those matching `spec.agents.selector`. Moving an agent to another host means applying it to another target. The Agent doesn't change.

`spec.overrides.<agent>` changes an agent in one target. It can replace model fields and limits, and merge provider fields. It can also take access away, so a stage can run the same agent with less, but never give it more:

- `tools.builtin` keeps only the listed built-in tools, in the target's provider's names, out of the agent's list for that provider (`[]` keeps none);
- `tools.mcp` narrows a server's `allowTools`, within the agent's own list when it has one;
- `permissions.ask` adds tools that need approval, which unattended hosts deny: `mcp` as `server/tool`, and `builtin` in the target's provider's names;
- `workspace: {access: read-only}` keeps the agent from changing its [workspace](#the-workspace).

```yaml
  overrides:
    reviewer:            # a shadow stage that only reads
      tools:
        builtin: [read, grep]   # this target's provider is managed-agents
        mcp: [{ref: git-host, allowTools: [get_pull_request]}]
```

An override that would add a tool fails `validate`, naming the field. Overrides change the agent's `resolvedDigest` in that target, never its `specDigest`.

### Structured answers

An agent that is a step in a pipeline can declare the JSON its final answer must match, with a JSON Schema (draft 2020-12) in `spec.output.schema`: a path to a JSON or YAML file, relative to the agent's file, or the schema itself.

```yaml
spec:
  output:
    schema:
      type: object
      properties:
        verdict: {enum: [approve, request-changes]}
        summary: {type: string}
      required: [verdict, summary]
```

`validate` checks that the schema is valid, self-contained (no `$ref` to another document) and that its root is `type: object`, since the answer is one JSON object. The schema is part of the agent's digests, in whichever form it's written, and targets can't change it. The host enforces it: plan fails on a provider that can't, rather than asking for JSON in the prompt. Today that's [claude-agent-sdk](providers/claude-agent-sdk.md#what-a-run-prints) (and `stub`); see [ADR 0019](adr/0019-agent-output-schema.md).

### Credentials and vaults

An McpServer names the secrets it needs with `secretRef`, in a remote's headers or a package's environment variables, or signs in with OAuth (see [Signing in to MCP servers](#signing-in-to-mcp-servers)). The target's secret source (`secrets.source`: the caller's environment, or a dotenv file) holds the values. A Vault decides which agents get them:

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Vault
metadata: {name: git-host}
spec:
  credentials:
    - name: git-host-token
      secretRef: GIT_HOST_TOKEN          # read from the secret source
      for: {mcpServer: {ref: git-host}}  # a server that uses GIT_HOST_TOKEN
    - name: gh-cli
      secretRef: GITHUB_PAT
      for: {env: GH_TOKEN}               # the run sees GITHUB_PAT as GH_TOKEN
```

```yaml
kind: Agent
spec:
  tools:
    mcp: [{ref: git-host}]
  vaults: [{ref: git-host}]
```

Once an agent lists a vault, it gets exactly the credentials of its vaults: a secret one of its servers needs that no vault grants for that server fails `validate`. An agent without vaults still gets every secret its servers name, and `validate` warns, so a project can move to vaults one agent at a time. A Vault never holds a value. The digest covers each credential's name, secret name and target, so granting one changes the agent's `resolvedDigest`.

Where a vault's credentials reach the run depends on the provider. Launchers pass only the vault's credentials into the run: see [claude-agent-sdk](providers/claude-agent-sdk.md) and [gitagent](providers/gitagent.md#limits). On [managed-agents](providers/managed-agents.md#vaults), apply keeps a host vault for each Vault, which sessions attach, and `solaria apply --rotate-secrets` sends changed values to it.

### Signing in to MCP servers

Hosted MCP servers often sign people in with OAuth instead of taking a token, and each person who connects gets their own. A remote that does sets `oauth`, and a Vault credential grants the target's sign-in in place of a secret ([ADR 0025](adr/0025-mcp-oauth-sign-in.md)):

```yaml
kind: McpServer
metadata: {name: tracker}
spec:
  remotes:
    - type: streamable-http
      url: https://mcp.tracker.example/mcp
      oauth: {}              # or {scopes: [read], clientId: ...}
---
kind: Vault
metadata: {name: tracker}
spec:
  credentials:
    - name: tracker
      oauth: {}
      for: {mcpServer: {ref: tracker}}
```

Each target signs in once, on a machine with a browser:

```console
$ solaria mcp login tracker -t dev
Open this URL to sign in: …
Signed Target "dev" in to McpServer/tracker (https://mcp.tracker.example/mcp).
```

`login` follows the MCP authorization specification: it finds the server's authorization server, uses the remote's `clientId`, Solaria's client ID metadata document or a client it registers, and signs in with PKCE in the browser. The tokens go to the OS keychain (Keychain, Credential Manager or Secret Service), one entry per target and server URL. They never reach the configuration, state, plans or rendered files. `solaria mcp status -t <target>` lists each sign-in and when its access token expires, and `solaria mcp logout` forgets one.

- **Local runs** (claude-agent-sdk and gitagent) send `Authorization: Bearer` from a variable named after the server, `SOLARIA_MCP_OAUTH_<SERVER>`. The `run` command `status` shows sets it with `solaria mcp token`, which prints a valid access token, refreshing it first when it's about to expire. A run reads its token when it starts, so a run that outlives the token loses the server partway through.
- **Managed Agents** gets the sign-in as an `mcp_oauth` credential in the host vault, with its refresh token, and refreshes it on its own. Apply sends it when the credential is created or with `--rotate-secrets`, and the keychain then forgets it: refresh tokens work once, so a sign-in has one holder. Plan fails when apply must send a sign-in the keychain doesn't have; later applies need none, so CI can apply once a person has.

A target acts as the account that signed in for it. Sign a shared target in with an account meant for it, such as a bot, since its routines otherwise act as one teammate for everyone. CI has no browser or keychain: use a server's static token through `secretRef` where it offers one.

### Routines

A Routine runs an agent on a schedule: a 5-field cron expression in an IANA timezone, and the task that starts each run, as text or a Markdown file ([ADR 0024](adr/0024-routines.md)). A target runs the routines it lists in `spec.routines`, and only those:

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Routine
metadata: {name: nightly-review}
spec:
  agent: {ref: reviewer}
  schedule: {cron: "0 18 * * 1-5", timezone: America/Sao_Paulo}
  task: {file: tasks/nightly-review.md}
---
kind: Target
metadata: {name: ma-cloud}
spec:
  provider: managed-agents
  routines: [{ref: nightly-review}]
```

The expression takes numbers, `*`, lists, ranges and steps, what every host that schedules runs accepts; names such as `MON`, `L`, `W`, `#`, `?` and shortcuts such as `@daily` fail `validate`. The timezone must be an IANA name, never `Local`, so a schedule means the same on every machine. `validate` also fails a target that lists a routine whose agent it doesn't receive, and warns about a routine no target lists, or that several do, since it then runs in each.

The routine is applied to the host's scheduler, which starts each run: Solaria still runs nothing (ADR 0002). Only providers whose host has a scheduler Solaria can write to can take one, so far [managed-agents](providers/managed-agents.md#routines) and [openbot](providers/openbot.md#routines). Plan fails for a target on any other provider that lists a routine. That includes [claude-code](providers/claude-code.md): Claude Code's own scheduled tasks are set up in a session, the desktop app or claude.ai, not from files Solaria writes.

A routine has its own digest, over its agent's name, schedule, task text and provider fields, outside the agent's: a new schedule never redeploys the agent. When the agent gets a new version, or its Environment or a vault a new host object, apply moves the routine to it. `status` shows each routine's schedule and next runs, and `solaria.lock` pins its digest.

### The workspace

Most agents work on files. The workspace is the folder they work on: by default the folder the run starts in, mounted into the container on `docker`. An agent says whether it may change it, and a target can say which folder it is:

```yaml
kind: Agent
spec:
  workspace: {access: read-only}     # read-write by default
---
kind: Target
spec:
  inputs:
    workspace: {path: ../product}    # relative to this file
```

Access is part of the agent, so a read-only workspace is in both digests; read-write, the default, leaves them as they were. Hosts enforce it or refuse it, never drop it: `docker` mounts the folder read-only, [srt](providers/claude-agent-sdk.md#isolating-process-runs-with-srt) on `process` leaves it out of the folders a run may write to, and the claude-agent-sdk launcher also denies its file-editing tools there. A plain `process` run can write anywhere its user can, and a Managed Agents session's files belong to the host, so a read-only workspace fails plan on both. An override can make the workspace read-only in one target, never writable again.

The folder belongs to the target, like the Environment, so binding it changes no digest. `validate` checks that it exists. A Managed Agents run doesn't work on a folder on your machine, so a bound folder fails plan there. `status -a` shows the workspace and whether it's read-only.

## Providers and placements

A **provider** is the code that talks to one kind of host. A **placement** is where that host keeps the agent's sandbox. "Local" isn't special: it's a target like any other.

| Provider | Placements | Agent loop | Tools run in |
|---|---|---|---|
| [`stub`](providers/stub.md) | `file` | nowhere: it writes files, for tests and examples | nowhere |
| [`gitagent`](providers/gitagent.md) | `docker` | gitagent, in a container image | the same container |
| [`claude-agent-sdk`](providers/claude-agent-sdk.md) | `process`, `docker` | the Claude Agent SDK, as a Node or Python process | the same process, on the machine that starts it or in a container image |
| [`managed-agents`](providers/managed-agents.md) | `cloud`, `self-hosted` | Claude Managed Agents | Anthropic's sandbox, or a worker container on your machine |
| [`openbot`](providers/openbot.md) | `app` | OpenBot, on a desktop or a self-hosted server | wherever OpenBot runs them |
| [`claude-code`](providers/claude-code.md) | `user`, `project` | your own Claude Code, in a session you start | the same session, on your machine |

### Built-in tools

Every host has built-in tools of its own, and they differ from host to host. So an agent lists them per provider, in each host's own names, and the provider checks them. MCP is different: every host follows the same standard, so `tools.mcp` is one list for all of them ([ADR 0023](adr/0023-provider-native-builtin-tools.md)).

```yaml
spec:
  tools:
    builtin:
      claude-agent-sdk: [Bash, Read, TodoWrite]
      managed-agents: [bash, read]
      gitagent: [exec, write_stdin, read_file]
    mcp: [{ref: git-host}]
  permissions:
    ask:
      mcp: [git-host/add_comment]
      builtin: {claude-agent-sdk: [Bash], managed-agents: [bash]}
```

- Each provider's page lists its host's tools. A name the host doesn't have, or a provider this build lacks, fails `validate`, and the error lists the names it has.
- In a target, the agent gets the list for that target's provider. If the agent lists tools for other providers but not this one, it gets none here, and plan warns; `[]` gives none without the warning. An agent with no lists at all gets no built-in tools anywhere.
- Every provider's list is part of the agent's digest, like `providers.<name>`, so an agent has one digest in every target. Changing one host's list changes it everywhere.
- `permissions.ask.builtin` is keyed the same way, and each list must be a subset of that provider's `tools.builtin`.
- Solaria passes the names through as written. A provider still adds what its host needs for other fields, such as Claude Code's `Skill` tool when the agent has skills.

Each provider declares its **capabilities**: which models it runs, which MCP transports it can use, whether it takes a custom sandbox image, whether it supports fallback models and approvals, and whether destroy deletes or archives. `plan` checks each agent against them before any host call, so an agent a host can't run fails early, with the reason. Smaller gaps are warnings, for example a limit the host doesn't enforce.

### Limits

`limits` bounds each run: `maxTurns`, `timeout`, `maxTokens` (input, output and cache tokens, as the host reports them) and `maxBudgetUsd` (the host's cost estimate). Whichever is reached first stops the run; the [claude-agent-sdk launcher](providers/claude-agent-sdk.md) then exits 1 with `error_max_turns`, `error_timeout`, `error_max_tokens` or `error_max_budget_usd`. Limits are budgets, not access, so `spec.overrides.<agent>.limits` can change them in either direction, and a host that can't enforce one only warns (ADR 0004).

Each provider says how it enforces each field: **native** when the host stops the run, **launcher** when Solaria's launcher watches the run and stops it, or not at all.

| Provider | `maxTurns` | `timeout` | `maxTokens` | `maxBudgetUsd` |
|---|---|---|---|---|
| [`claude-agent-sdk`](providers/claude-agent-sdk.md) | native | launcher | launcher | native |
| [`gitagent`](providers/gitagent.md) | native | native | not enforced | not enforced |
| [`managed-agents`](providers/managed-agents.md) | not enforced | not enforced | not enforced | not enforced |

Fields that only one host understands go under `providers.<name>`: on a Target for host settings, such as `providers.gitagent.platform`, and on an Agent for host-specific agent fields. Validate warns that they make a definition less portable.

## The sandbox

An **Environment** describes the machine the agent's tools run on, in a form every host can build. Its `spec`:

- `packages`: apt, cargo, gem, go, npm and pip packages, each in its manager's own pin syntax. This is the same list Managed Agents' cloud environments take.
- `network`: `limited` (the default) or `unrestricted`, extra hosts to `allow`, and whether `packageManagers` may reach their registries.
- `resources`: memory and disk.
- `image`: a container image, or a Dockerfile, to start from instead of the Solaria sandbox base. Only container placements take it.
- `isolation`: `srt` wraps each run on the `process` placement in Anthropic's [sandbox-runtime](https://github.com/anthropics/sandbox-runtime), so a local process gets a boundary too. Containers have their own, so they refuse it.
- `setup`: steps that prepare the workspace before each run, such as cloning a repository. See [Setup steps](#setup-steps).

A target gives Environments to its agents in `spec.environments`. Each entry names an Environment in `ref` and, like the target's own `spec.agents`, selects agents with `agents`. The entry without `agents` is the default, for every agent no other entry selects; a target has at most one. A single entry is the default even when it has `agents`:

```yaml
kind: Target
metadata: {name: prod}
spec:
  provider: managed-agents
  placement: cloud
  environments:
    - ref: review                     # every other agent
    - ref: data                       # agents labeled sandbox: data
      agents: {selector: {matchLabels: {sandbox: data}}}
```

An agent gets exactly one Environment: `validate` fails when two entries select the same agent, or when no entry selects an agent and there's no default. A target without `spec.environments` gives its agents the built-in sandbox, named `default`: the host's own, with nothing added. `default` is reserved, so no Environment can take the name.

Environments are shared. Several targets can reference the same one, so the sandbox is written once whether the agents run in a local container or in the cloud. The Environment belongs to the target's side, like the overrides, so it's in neither digest: moving an agent to another Environment changes what the host builds, not the agent.

Hosts that keep the sandbox as an object of their own, such as Managed Agents environments, get one per Environment the target's agents use, with the logical ID `Environment/<name>` (ADR 0012). Plan shows them before the agents, and deletes an Environment's object once no agent in the target uses it. Launchers and images build the sandbox into each agent instead, so their Environments have no object of their own.

Container placements build images on the **Solaria sandbox base**, which follows the Managed Agents cloud sandbox: Ubuntu 24.04 with Node, Python, Go, Rust, Java, Ruby and PHP. An agent that works in a local container finds the same tools in the cloud. Docker can't enforce network host lists or disk limits, so plan warns about them.

### Setup steps

Preparing a workspace is usually deterministic: clone a repository, install its dependencies, fetch a dataset. An Environment's `setup` does it before the agent's first turn, so the agent doesn't spend tokens on it. Each step has a `name` and a `run` script, which runs with `sh -e` in the workspace, in order, on every run ([ADR 0022](adr/0022-environment-setup-steps.md)):

```yaml
kind: Environment
metadata: {name: product}
spec:
  packages: {apt: [git]}
  setup:
    - name: clone
      run: >-
        [ -d product ] ||
        git -c http.extraHeader="Authorization: Bearer $GH_TOKEN"
        clone --depth 1 --branch "$REF" "$REPO_URL" product
      env:
        - {name: REPO_URL}                       # every target must set it
        - {name: REF, value: main}               # a default
        - {name: GH_TOKEN, secretRef: GH_TOKEN}
    - name: deps
      run: cd product && npm ci
---
kind: Target
spec:
  environments: [{ref: product}]
  inputs:
    setup:
      env:
        - {name: REPO_URL, value: https://dev.example.com/org/product.git}
        - {name: GH_TOKEN, secretRef: PRODUCT_TOKEN}
```

- **Variables.** A step's `env` entry takes a `value`, a `secretRef`, or neither, in which case every target that uses the Environment must set it. A target's `spec.inputs.setup.env` replaces the variable of that name in every step of every Environment it uses. `validate` fails on a required variable a target doesn't set, and on a target value no step declares.
- **What a step sees.** A step gets `PATH`, `HOME` and its own variables, and from the claude-agent-sdk launcher also the locale and proxy variables a run may see. It never gets the run's secrets or another step's, and the run never gets a step's: a step's secret is read from the target's secret source for that step only. State, plans and the files apply writes name a secret, never its value. Keep a token out of the URL you clone, since git saves the URL in the clone's `.git/config`, which the agent can read.
- **Output and failure.** A step's output goes to the run's stderr, not to the agent. A step that fails stops the run before the agent starts: the claude-agent-sdk launcher prints a result with `subtype: error_setup` and exits 2.
- **The workspace isn't emptied.** Steps run in the workspace as it is, so a step that runs again must cope with what it left last time, as `[ -d product ] ||` does above.
- **Trust.** A step is a script someone reviewed, like a package list. It runs as the run's user, and on `process` with srt it runs before srt starts, outside its limits.

Setup doesn't change an agent's digests: like the rest of the Environment, it's where the agent runs, not what it is. The bundle, image or worker that carries the steps changes, so plan shows an update.

| Placement | Setup |
|---|---|
| claude-agent-sdk `process` | The launcher runs it before the run, and before srt starts, so it can prepare a workspace that's read-only to the agent. |
| claude-agent-sdk `docker`, gitagent | It runs inside the container before the agent starts. The workspace is mounted read-only when the agent's is, so a read-only workspace with setup fails plan. |
| managed-agents `self-hosted` | The worker runs it at the start of each session, before it serves the session's tools. Sessions share the worker's workdir. When a step fails, every tool call of that session returns the failure. |
| managed-agents `cloud` | Nothing of Solaria's runs before a session, so setup fails plan. |

## Identity

Every agent has three identities:

- **Logical ID**, such as `Agent/reviewer`: the kind and name in the YAML.
- **`specDigest`**: a SHA-256 of the agent as written, including the contents of its instruction and skill files. It's the same in every target.
- **`resolvedDigest`**: the same, after the target's overrides. It identifies what actually runs.

Neither digest includes the provider or the placement, so the same definition has the same digest on every host. Nor do they include the agent's name, so two agents written the same way share a digest. The digests use RFC 8785 canonical JSON, so reordering keys or files doesn't change them, and changing one byte of a skill does.

`solaria digest` prints them from the configuration alone, without state or host calls, so CI and other tools can compute them:

```console
$ solaria digest -t local -a hello
AGENT        SPEC DIGEST                                                              RESOLVED DIGEST
Agent/hello  sha256:08ffaed7b158236f52eb743bb34362fe8fc394e6c9399cf06e771fb2d26ffe2f  sha256:08ffaed7b158236f52eb743bb34362fe8fc394e6c9399cf06e771fb2d26ffe2f
```

`-a` picks agents and can be repeated. Without `-t`, digest prints only each `specDigest`. `-o json` gives the same in a fixed shape, with the definition format the digests were computed in.

**Inside the run**, on `claude-agent-sdk` and `gitagent`, the agent and its tools see `SOLARIA_LOGICAL_ID`, `SOLARIA_TARGET`, `SOLARIA_SPEC_DIGEST` and `SOLARIA_RESOLVED_DIGEST`, so they can tag what they produce with the version that produced it. Managed Agents environments don't take variables, so runs there don't get them.

**In telemetry**, a target's `telemetry` sends the identity as OpenTelemetry resource attributes: `gen_ai.agent.name`, `gen_ai.agent.version` and `service.version` (both the `resolvedDigest`), `solaria.agent.spec_digest` and `solaria.target`. `telemetry.resourceAttributes` adds your own, such as `service.namespace` to keep agents with the same name in different projects apart:

```yaml
  telemetry:
    endpoint: http://collector:4318
    resourceAttributes: {service.namespace: payments}
```

They can't replace Solaria's attributes: `gen_ai.agent.*`, `service.name`, `service.version` and `solaria.*` keys fail `validate`.

The **host binding** maps the logical ID to the host's own identity: an image tag, or a Managed Agents agent ID and version. Providers also write the logical ID and digests onto the host object, in labels or metadata, so a trace or a console view can be traced back to the definition. On Managed Agents, the metadata also names the target and the Environment.

## State

Each target's state records, for each agent: its provider and placement, both digests, the host binding, a `remoteHash` of the host object, the git commit it was applied from, when and by whom, and a history of earlier bindings. Targets whose host keeps an object for each Environment, such as a Managed Agents environment, also have `environments` entries (ADR 0012), and host vaults have `vaults` entries (ADR 0016). State written before ADR 0020 has one `host` entry instead; Solaria reads it as the target's default Environment, so the object is updated in place rather than created again.

State never holds secret values, only the names of secrets. Each target has its own state, so give every developer their own targets, with a name prefix on host objects.

By default state is a local file, `.solaria/state/<target>.json`. It's gitignored, and a lock file next to it (`<target>.lock`) stops two applies on the same machine from running at once. That suits personal targets. A shared target, such as one a pipeline applies, keeps its state where everyone who applies it can reach it, with `spec.state` on the Target:

```yaml
apiVersion: solaria.sh/v1alpha1
kind: Target
metadata: {name: production}
spec:
  provider: managed-agents
  placement: cloud
  state:
    azureBlob:
      account: agentstate      # <account>.blob.core.windows.net
      container: solaria         # must exist; Solaria doesn't create it
      prefix: teams/platform      # optional: the blob is teams/platform/production.json
```

With `azureBlob`, the state is a blob holding the same JSON as the local file, and the lock is a lease on that blob. A command that writes takes the lease and renews it until it finishes, so a run that stops without releasing it frees the target within a minute; `solaria force-unlock` breaks it sooner. Credentials come from the Azure credential chain, never from project files: environment variables (`AZURE_CLIENT_ID` and friends), workload identity, a managed identity, or an `az login`. In an Azure DevOps pipeline, the `AzureCLI@2` task provides the login. The identity needs read and write access to blobs in the container, such as the Storage Blob Data Contributor role.

`spec.state` isn't part of any digest. Commands find a target's state through its Target, so keep the Target in the configuration until you've run `destroy` on it; a target that has left the configuration is looked for in local state.

## The workflow

```console
$ solaria validate                # schema, references, files
$ solaria digest -t <target>      # each agent's digests, offline
$ solaria lock -t <target>        # pin them, for review in git
$ solaria plan -t <target>        # what apply would do
$ solaria apply -t <target>       # do it, after confirming
$ solaria plan -t <target> --out <file> # save the plan for review
$ solaria apply <file>            # apply exactly that plan
$ solaria status                  # what's deployed where
$ solaria status -t <target> -a <agent> # how to start it
$ solaria destroy -t <target>
```

`-t` names the target and `-a` picks agents in it. That isn't Terraform's `-target`, which limits an apply to some resources; in Solaria that's `-a`.

`plan` loads the files, resolves each agent in the target, checks capabilities, refreshes the state from the host, and compares. It shows each change by field, and the new `resolvedDigest`:

```text
Target ma-cloud (managed-agents/cloud)

  ~ Agent/reviewer
      ~ instructions[1]: text changed (5 lines -> 6 lines)
      resolvedDigest: sha256:ff171fe9c371 -> sha256:6c03b2a1e8d4
      note: creates a new agent version; sessions pinned to an earlier one keep it

Plan: 0 to create, 1 to update, 0 to replace, 0 to delete or archive.
```

Symbols: `+` create, `~` update, `-/+` replace (the agent moved to another provider or placement), `-` delete, and `-/archive` for hosts that can only archive.

**Drift.** Refresh asks the host for each object. An object changed outside Solaria, for example in a console, plans an update that puts the definition's version back. One deleted outside Solaria plans a create. `plan --refresh=false` skips the host calls.

**Rollback** is a checkout and an apply: `git checkout <earlier commit>` and `solaria apply`. Hosts that version agents, such as Managed Agents, create a new version with the old content, and the history in state shows that both versions share a `resolvedDigest`.

### Applying a reviewed plan

From CI, a plan can be posted on a pull request and then applied exactly as reviewed (ADR 0018):

```console
$ solaria plan -t prod -o json            # the plan, for programs
$ solaria plan -t prod --out prod.plan    # the text plan, and the JSON saved to prod.plan
$ solaria apply prod.plan                 # apply it, if nothing changed since
```

`apply <file>` takes no `-t`, `--refresh` or `--rotate-secrets`: the file names its target and the options it was planned with. Project paths come after the file, as for `plan`. It takes the target's lock, plans again from the current checkout, state and hosts, and applies without asking, but only if the new plan matches the file. It changes nothing, and lists what differs, when:

- the state's lineage or serial changed, for example because someone applied in between;
- an agent's digests, or a host object's or vault's digest, changed, for example because the checkout isn't the one that was planned;
- a step's action changed, for example because refresh found drift;
- the file was made by another Solaria version, or for another definition format.

Applying increments the serial, so a saved plan applies once. With a lock file, the target's pins are checked when the plan is made and again when it's applied. The file holds digests and names, never a definition's text or a secret's value, so it's safe to keep as a CI artifact. It doesn't hold the definitions either: apply needs the same checkout.

The JSON, from `-o json` or in a saved plan:

```json
{
  "format": "solaria.sh/plan/v2",
  "solariaVersion": "v0.16.0",
  "definitionFormat": "solaria.sh/definition/v2",
  "target": "prod",
  "provider": "managed-agents",
  "placement": "cloud",
  "options": {"refresh": true, "destroy": false, "rotateSecrets": false},
  "state": {"lineage": "7e1d2c3b-4a5f-4e6d-8c7b-6a5f4e3d2c1b", "serial": 4},
  "source": {"commit": "0123456789abcdef0123456789abcdef01234567"},
  "environments": [
    {
      "id": "Environment/review",
      "action": "no-op",
      "before": {"digest": "sha256:5d1e…"},
      "after": {"digest": "sha256:5d1e…"}
    }
  ],
  "agents": [
    {
      "id": "Agent/reviewer",
      "action": "update",
      "before": {"specDigest": "sha256:ff17…", "resolvedDigest": "sha256:ff17…"},
      "after": {"specDigest": "sha256:6c03…", "resolvedDigest": "sha256:6c03…"},
      "changes": [{"path": "instructions[1]", "old": "5 lines", "new": "6 lines", "text": true}],
      "notes": ["creates a new agent version; sessions pinned to an earlier one keep it"]
    }
  ],
  "summary": {"create": 0, "update": 1, "replace": 0, "delete": 0},
  "diagnostics": []
}
```

| Field | |
|---|---|
| `format` | `solaria.sh/plan/v2`. Fields are added compatibly; removing or changing one makes a new format. |
| `solariaVersion`, `definitionFormat` | The Solaria that made the plan, and the [definition format](#identity) its digests use. `apply <file>` refuses a plan from another version or format. |
| `target`, `provider`, `placement` | Where the plan applies |
| `options` | The flags it was planned with: `refresh`, `destroy` (a plan from `plan --destroy`, which `apply <file>` applies as a destroy), `rotateSecrets` |
| `state` | The state planned from: `lineage`, absent while the target has no state, and `serial`, `0` then |
| `source` | The git `commit` planned from, and `dirty` when the worktree had uncommitted changes |
| `environments` | One step per Environment the provider keeps an object for (ADR 0012), sorted by `id` |
| `vaults` | Host vaults, when the provider keeps them (ADR 0016), sorted by `id`. `rotate` means apply sends every credential's value again. |
| `agents` | One step per agent in the configuration or the state, sorted by `id`, no-ops included |
| `summary` | How many steps create, update, replace and delete, host objects included |
| `diagnostics` | Warnings found while planning, each with `severity`, `file`, `line`, `column` and `message`. A plan with errors prints no JSON and exits 1. |

Every step has `id` and `action` (`create`, `update`, `replace`, `delete` or `no-op`), and may have:

| Field | |
|---|---|
| `before`, `after` | What's applied now and what the step applies. For an agent, its `specDigest` and `resolvedDigest`; for a host object or vault, the `digest` its provider computes. `before` is absent for a create and `after` for a delete. |
| `changes` | The changed fields as the text plan shows them: `path`, `old` and `new`. With `text`, `old` and `new` summarize long text, such as `5 lines`. |
| `reason` | Why the action isn't plain from the changes, such as drift or a move to another provider |
| `notes` | Things the person applying should know |

## Starting an agent

Solaria doesn't run agents (ADR 0002). On providers whose agents run where you start them, `claude-agent-sdk` and `gitagent`, apply records the command, and `status -a` shows it with what it needs:

```console
$ solaria status -t local-sdk -a hello
Target local-sdk (state serial 2)
  OBJECT       PROVIDER                  HOST ID                                    VERSION       DIGEST               APPLIED           CONFIGURATION
  Agent/hello  claude-agent-sdk/process  .solaria/claude-agent-sdk/local-sdk/hello  3f9c1a0d2b7e  sha256:08ffaed7b158  2026-11-01 10:00  up to date

  runtime: @anthropic-ai/claude-agent-sdk@0.3.319
  run: node /work/project/.solaria/claude-agent-sdk/local-sdk/hello/3f9c1a0d2b7e/launch.mjs
  task: after the command with -p, or on stdin
  workspace: the directory it runs in
  environment: ANTHROPIC_API_KEY, GITHUB_TOKEN
  prints: solaria.sh/result/v1
```

Scripts should read `solaria status -o json` rather than the state file, whose format can change. It prints this shape, narrowed by `-t` and `-a`:

```json
{
  "targets": [
    {
      "name": "local-sdk",
      "serial": 2,
      "inConfiguration": true,
      "locked": false,
      "agents": [
        {
          "logicalId": "Agent/hello",
          "provider": "claude-agent-sdk",
          "placement": "process",
          "hostId": ".solaria/claude-agent-sdk/local-sdk/hello",
          "version": "3f9c1a0d2b7e",
          "runtime": "@anthropic-ai/claude-agent-sdk@0.3.319",
          "specDigest": "sha256:08ffaed7b158...",
          "resolvedDigest": "sha256:08ffaed7b158...",
          "appliedAt": "2026-11-01T10:00:00Z",
          "configuration": "upToDate",
          "run": "node /work/project/.solaria/claude-agent-sdk/local-sdk/hello/3f9c1a0d2b7e/launch.mjs",
          "invocation": {
            "argv": ["node", "/work/project/.solaria/claude-agent-sdk/local-sdk/hello/3f9c1a0d2b7e/launch.mjs"],
            "workspace": "cwd",
            "workspaceAccess": "read-write",
            "task": {"flag": "-p", "stdin": true},
            "env": ["ANTHROPIC_API_KEY", "GITHUB_TOKEN"],
            "result": "solaria.sh/result/v1"
          }
        }
      ]
    }
  ]
}
```

| Field | |
|---|---|
| `serial` | The state's serial; `0` when the target has no state yet |
| `inConfiguration` | `false` for a target that only has state left |
| `locked` | `solaria.lock` pins the target; each agent's `lockedDigest` is its pinned `resolvedDigest` |
| `environments` | On the target: the objects its provider keeps for Environments: `id`, `provider`, `placement`, `hostId`, `version`, `digest`, `appliedAt`, and `usedBy`, the agents the configuration gives each. On an agent: `environment`, the Environment's `name` and the `hostId` to start sessions in, when its provider keeps one. |
| `vaults` | On the target: host vaults, when its provider keeps them, with the same fields as `environments`, `usedBy` being the agents whose sessions attach each. On an agent: the vaults to attach when starting a session, as `name` and `hostId`. |
| `runtime` | What runs the agent loop, at the version applied: `gitagent@<commit>`, `@anthropic-ai/claude-agent-sdk@<version>` or `claude-agent-sdk@<version>`, or `agent_toolset_20260401` on Managed Agents, whose runtime can't be pinned. Results depend on the harness as well as the model, so compare it before comparing runs. Absent for agents applied before Solaria recorded it. |
| `routines` | On the target: the [routines](#routines) it runs or has state for, each with `logicalId`, `provider`, `placement`, `hostId`, `agent`, `cron` and `timezone` as applied (as configured, when not applied), `digest`, `appliedAt`, `configuration` (`upToDate`, `changed`, `removed` or `notApplied`), `lockedDigest`, and `nextRuns`, the next three times the expression fires. `status` works these out without asking the host, so a run the host skips, for example while the routine is paused there, still shows. |
| `annotations` | The agent's `metadata.annotations`, read from the configuration rather than state, since they're never applied. Absent for an agent the configuration no longer has. |
| `configuration` | `upToDate`, `changed`, `overridesChanged` (only the target's overrides), `removed` (from the configuration), `notApplied`, or `noLongerSelected` (pinned in `solaria.lock`, neither applied nor selected). An agent that isn't applied has only `logicalId`, `annotations`, `configuration` and `lockedDigest`. |
| `run` | The command for a POSIX shell, run from the workspace unless the target binds one. The task goes after it. |
| `invocation` | The same command, for programs. Absent for providers whose host runs the agent, and for agents applied before Solaria recorded it. |

The `invocation`:

| Field | |
|---|---|
| `argv` | The command and its arguments, without the task. `{workspace}` in an argument stands for the workspace's absolute path. |
| `workspace` | `cwd`: run the command in the workspace. `mount`: `argv` mounts it through `{workspace}`. `path`: the target binds `workspacePath`, which the command works on wherever it starts. |
| `workspacePath` | The absolute path of the folder the target binds |
| `workspaceAccess` | `read-write` or `read-only`: what the agent may do to its workspace, which the host enforces. Absent for agents applied before Solaria recorded it. |
| `task` | `flag` comes before the task, as in `-p "Review the diff."`. With `stdin`, the command also reads the task from stdin when the flag isn't given. |
| `env` | Variables the command reads from the caller's environment |
| `envFile` | The dotenv file the secrets come from |
| `signIns` | The MCP OAuth access tokens the command reads, each as `env`, `server` and `url`. Set each variable to the output of `solaria mcp token <server> -t <target> --url <url>`, as `run` does. |
| `result` | What the command prints on stdout, when it's a format Solaria defines: `solaria.sh/result/v1` is the launcher's JSON (see [claude-agent-sdk](providers/claude-agent-sdk.md#what-a-run-prints)) |

Both name secrets, never their values.

## Pinning targets

State records what is deployed. `solaria.lock` records the other half: what a target is allowed to run. It's a JSON file next to `.solaria/`, committed to git, that pins each agent and [routine](#routines) of a target to its digests (ADR 0013):

```console
$ solaria lock -t prod
Locked Target "prod" in solaria.lock:
  +  Agent/triage    sha256:aee6fa6c5659
  +  Routine/weekly  sha256:5b0e17c2a94d
```

Once a target is in the lock, `plan` and `apply` refuse to deploy anything else to it, before any host call. They fail when an agent's `resolvedDigest` differs from its pin, when the target selects an agent the lock doesn't list, and when the lock lists an agent the target no longer selects; likewise for a routine's digest and the routines the target lists. Each error ends with the command that accepts the change:

```text
solaria.lock: error: Target "prod" is locked to Agent/triage at resolvedDigest sha256:aee6…, but the configuration resolves to sha256:9d21…; run solaria lock -t prod -a triage to promote it
```

So promoting a change is: run `solaria lock -t prod -a triage`, commit, have the diff reviewed, and apply after the merge. When and whether to promote stays with your team.

- Without `-a` or `-r`, `lock` pins every agent the target selects and every routine it lists, and drops the rest. With `-a` (agents) or `-r` (routines), it updates only those.
- A pin whose digests haven't changed is left as it is, so the diff shows only real changes.
- Each pin records the commit it was computed from, unless the worktree had uncommitted changes.
- `lock` reads only the configuration: no state, no host. `--lock-file` points at another file.
- Targets not in the lock aren't checked, so personal and dev targets work as before. `solaria lock -t <target> --remove` unpins one.
- `validate` checks the file, and `status` adds a `LOCKED` column for locked targets. `destroy` ignores the lock.

A locked target whose source has moved on keeps running the version it has until that version is promoted. To redeploy it from scratch, check out the commit its pins record.

## What Solaria doesn't do

Solaria never runs an agent loop. It defines, deploys and tracks agents; hosts run them. Promotion between targets, autonomy levels and evals belong to the team's own process, which can use Solaria's digests to tie results to definitions.
