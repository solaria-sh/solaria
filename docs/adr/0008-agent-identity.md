---
status: accepted
date: 2026-11-04
decision-makers: Renan Tarouco da Fonseca
---

# Agent identity: logical ID, two digests, host binding

> [ADR 0020](0020-targets-and-environments.md) renamed the `Environment` kind this ADR calls an environment to `Target`, and `-e/--environment` to `-t/--target`. The identity names it as `SOLARIA_TARGET`, `solaria.target` and the Managed Agents metadata key `solaria_target`; `solaria_environment` names the agent's Environment, the sandbox that ADR 0020 made a kind of its own, which stays out of the digests as the sandbox always has.

## Context and problem statement

The same agent may run on a laptop, in staging on one host and in production on another. Traces, evals and rollbacks need to identify the agent, and the exact definition, independently of where it runs. Each host has its own IDs and versions, for example Managed Agents' agent ID and version number.

## Decision drivers

- Identity that's stable across hosts.
- The ability to tell exactly which definition is running.
- Reuse of observability conventions.
- No secrets in identifiers.

## Considered options

- Host IDs and versions only.
- A semantic version written by hand.
- A logical ID plus content digests, with a host binding recorded in state.

## Decision outcome

Chosen option: "A logical ID plus content digests". An agent's identity has three layers:

| Layer | Answers | Value |
|---|---|---|
| Logical ID | Which agent? | `Agent/<metadata.name>`; never changes |
| Content digests | Exactly which definition? | `sha256:` over the RFC 8785 canonical JSON of the agent |
| Host binding | Where, and as what? | IDs and versions returned by the provider, stored in state (ADR 0009) |

There are two digests:

- **`specDigest`:** the agent and everything it references, **before** environment overrides. It means "what we wrote", and stays the same in every environment.
- **`resolvedDigest`:** the same, **after** overrides. It means "what actually runs here."

What the digest input includes and excludes:

- **Included:** the contents of instruction files, a map of skill file paths to SHA-256, the resolved McpServer specs, the model binding, permissions and limits.
- **Secrets:** only their reference names, never their values.
- **Excluded:** the provider and placement, so the digest identifies the agent independently of the host.

**Digest input format `solaria.sh/definition/v2`** (implemented in `internal/resolve`; `v1` until ADR 0023). The format name is part of the input, so a new format gives new digests on purpose. Normalization rules:

- **Left out:** the agent's name, labels and annotations (the logical ID covers who it is), the environment's sandbox, secrets and telemetry, and secret values.
- **Instructions:** file contents in the listed order. File names don't count, so renaming a file keeps the digest.
- **Skills:** keyed by skill name. Each holds a map of file path (forward slashes) to SHA-256. Hidden files and folders are skipped, and so are file modes.
- **Line endings:** CRLF becomes LF in instruction and skill files that contain no NUL byte, so Windows and Unix checkouts agree.
- **Order:**
  - sorted where order carries no meaning: each provider's list in `tools.builtin` and `permissions.ask.builtin`, `permissions.ask.mcp`, `allowTools`;
  - kept where it does: instructions, `model.fallback`.
- **MCP servers:** the referenced McpServer spec, keyed by name.
- **Built-in tools:** `tools.builtin` and `permissions.ask.builtin` keyed by provider, with every provider's list, not only the target's (ADR 0023), so an agent has one digest in every target. A provider with an empty list (`[]`) and a provider with no list are different values.
- **Values:** `limits.timeout` is normalized (`90m` and `1h30m` are equal). Empty lists encode as `[]`.
- **Vaults:** each referenced Vault keyed by name, its credentials sorted by name, each with its secret's name, or `oauth` for an MCP OAuth sign-in (ADR 0025), and its target. Never a value or a token.
- **Output:** `{"schema": ...}`, the parsed output schema (ADR 0019). Inline, JSON and YAML schemas give the same value; the file's name doesn't count.
- **Fields added later:** a field added to the format after it shipped is left out of the input when it's empty, so agents that don't use it keep their digests and the format keeps its name. `vaults` (ADR 0016), `output` (ADR 0019), `workspace` (ADR 0017), `limits.maxTokens` and `limits.maxBudgetUsd` (ADR 0004), and a remote's `oauth` and a credential's `oauth` (ADR 0025) are such fields; `workspace` is present only when the workspace is read-only, since read-write is the default. `repositories` (ADR 0017) and a credential's `gitHost` were such fields until ADR 0022 removed them: agents without them keep their digests, and documents with them no longer load. Changing what an existing field holds, or how it's normalized, still needs a new format.
- **Overrides:**
  - `model` and `limits` replace field by field;
  - `providers` merges as an [RFC 7386](https://www.rfc-editor.org/rfc/rfc7386) JSON Merge Patch, where `null` removes a field.

### Observability

This follows the [OpenTelemetry GenAI conventions](https://github.com/open-telemetry/semantic-conventions-genai) (currently at Development stability):

- `gen_ai.agent.id` = the host's resource ID (OTel defines it as the hosted agent resource's identifier);
- `gen_ai.agent.name` = the logical name;
- `gen_ai.agent.version` = `resolvedDigest`;
- namespaced extras: `solaria.agent.spec_digest`, `solaria.environment`;
- `service.version` = `resolvedDigest` too, for backends that group by service version (added 2026-11-10).

An Environment's `telemetry.resourceAttributes` adds attributes of the team's own, such as `service.namespace`, which keeps agents with the same name in different projects apart without changing the logical ID. They can't replace the attributes above: `validate` rejects `gen_ai.agent.*`, `service.name`, `service.version` and `solaria.*` keys. (`service.name` was added when this was built: `OTEL_SERVICE_NAME` takes precedence over it, so it would be dropped silently.) Keys are letters, digits, `.`, `_` and `-`; values are percent-encoded in `OTEL_RESOURCE_ATTRIBUTES`. Like the rest of `telemetry`, they're outside the digests, and a change to them is an environment change that providers plan as an update (see "What the digests don't cover").

There's deliberately no attribute carrying the git commit. It would be rendered into every bundle or image, so every commit would update every agent, changed or not. `resolvedDigest` already identifies the version, and the commit stays in state and in `solaria.lock`.

Providers inject these where the runtime allows it. Neither v0 runtime fully allows it today (M1 spikes):

- **gitagent** ignores `OTEL_RESOURCE_ATTRIBUTES` and sends only `service.name` and `service.version`. The provider sets `OTEL_SERVICE_NAME=<agent name>`, and we'll propose upstream support for the standard variable.
- **Managed Agents** spans already carry `gen_ai.agent.id` and `gen_ai.agent.name`, but no agent version, and destinations can't add attributes.

So **Solaria's state is the join key**: a trace's host ID (plus the session's pinned version, where known) maps through the binding `history` to `resolvedDigest`. An OTel Collector `resource` processor can attach the attributes downstream when needed.

### Identity inside the run

Added 2026-11-10. Where a provider controls the run's environment variables (the `claude-agent-sdk` placements and `gitagent`), the run gets:

- `SOLARIA_LOGICAL_ID`, for example `Agent/triage`;
- `SOLARIA_ENVIRONMENT`;
- `SOLARIA_SPEC_DIGEST` and `SOLARIA_RESOLVED_DIGEST`.

The agent and its tools can tag what they produce with the version that produced it. All four come from the definition and the environment's name, so they change only when the digests or the environment do, and cause no extra updates. On `managed-agents`, they're set if its environments accept variables; otherwise the provider documents the gap. As built, they don't (an environment takes only networking and packages), and the provider's page says so.

### Annotations

Added 2026-11-10. `metadata.annotations` is a map of strings for facts about how an agent is operated that aren't part of what it is: its trigger, owner, gates, the metric it's judged by, its target autonomy. Labels can't carry these, because label values are restricted and meant for selectors. ADR 0024 moved schedules that a host runs into a `Routine` kind, which has a digest of its own; annotations keep the triggers Solaria doesn't manage. Annotations are:

- left out of both digests, so changing one never redeploys anything;
- never sent to hosts, so they cause no updates and no host metadata limits apply;
- shown by `solaria status -o json`, read from the configuration rather than from state, since an annotation change is never applied.

Solaria stores them and never interprets them (ADR 0010).

As built, every kind's `metadata` takes annotations, though only an agent's are shown. Keys have the form of label keys; values are any text, unlike labels, whose values are short and restricted.

### Host metadata

Providers write the logical ID and both digests onto host objects where possible (for example, Managed Agents' agent `metadata`). That enables drift detection, import later, and finding orphaned objects.

Signing digests (sigstore/cosign, A2A signed Agent Cards) is deferred.

### Consequences

- Good, because the same inputs give the same digests on any machine.
- Good, because traces can be grouped by logical agent across hosts and still tell versions apart.
- Bad, because canonicalization must be exact. A change in how inputs are assembled changes every digest, so the digest input format is versioned.

### Confirmation

Golden tests, in `internal/resolve`, check that:

- reordering keys, documents, files or unordered lists leaves the digest unchanged;
- changing line endings or adding a hidden file leaves it unchanged;
- changing one byte of a skill changes it;
- environment overrides change `resolvedDigest` but not `specDigest`.

The golden files pin the digests themselves, so an accidental format change fails the build.

**What the digests don't cover.** The environment's sandbox, secrets and telemetry are left out, so the same agent has the same digest everywhere. A host still needs to notice when they change. Providers do that with digests of their own, kept in the binding's outputs. For example, gitagent keeps one each for the sandbox, the generated image and the run command. A provider plans an update when one of them moves, even though the agent's digests stay the same.

## More information

- [RFC 8785: JSON Canonicalization Scheme](https://www.rfc-editor.org/rfc/rfc8785)
- [OTel GenAI attributes](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/docs/registry/attributes/gen-ai.md)
- Revised in M5: how providers track environment changes the digests leave out.
- Revised 2026-11-10 (Fidelity and polish): annotations, identity inside the run, `service.version` and `telemetry.resourceAttributes`, and why there's no git-commit attribute. A project namespace in the logical ID was considered and deferred: `service.namespace` covers the telemetry collision without migrating state. The agent's output schema joins the digest input under [ADR 0019](0019-agent-output-schema.md).
- Revised for ADR 0016: fields added later are left out when empty, and vaults join the input.
- Revised for ADR 0017: a read-only workspace, the agent's repositories with their access, and a credential's git host join the input.
- Revised for ADR 0022: the agent's repositories and a credential's git host leave the input. Both were omitted when empty, so the format keeps its name.
- Revised for ADR 0023: `tools.builtin` becomes a map from provider to that host's tool names, and `permissions.ask` an object of `mcp` and `builtin`. Both change what an existing field holds, so the format becomes `solaria.sh/definition/v2`, and every digest changes once.
