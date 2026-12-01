---
status: accepted
date: 2026-12-01
decision-makers: Renan Tarouco da Fonseca
---

# Built-in tools use each host's own names, listed per provider

## Context and problem statement

ADR 0004 gave `tools.builtin` a vocabulary of Solaria's own: `shell`, `read`, `write`, `edit`, `glob`, `grep`, `web_fetch` and `web_search`. Each provider translates these to its host's tools: `shell` becomes `Bash` in Claude Code, `bash` in Managed Agents, and `exec` plus `write_stdin` in gitagent. That works where hosts agree, but built-in tools are where they agree least. Each host has a set of its own, and it changes with the host's versions.

The shared vocabulary is a lowest common denominator. A tool only one host has can't be enabled: Claude Code's `TodoWrite`, `Task` and `NotebookEdit`, or gitagent's `plan`, `memory` and `subagent`. `spec.providers.<name>` passthrough doesn't help, since Managed Agents rejects passthrough for fields Solaria sets, and claude-agent-sdk has no Agent passthrough. Where a host lacks a word, Solaria makes up a mapping, so gitagent's `glob` and `grep` silently mean `shell`. The `list` decision (board item closed 2026-12-01) showed the vocabulary question coming back each time a host has a tool the others don't.

Solaria's job is to make agents declarative, not to define a standard of its own. It adopts a standard only where every host already follows one, as with MCP. Built-in tools aren't such a case. How should an agent declare them?

## Decision drivers

- Declarative over normative: a definition names what the host offers, and Solaria doesn't invent names.
- Every tool a host offers can be enabled, without waiting for a word in Solaria's vocabulary.
- One agent still deploys to several targets with different providers (`examples/reviewer` runs in three).
- A typo or a tool the host doesn't have is caught before anything is applied.
- An agent keeps one digest everywhere (ADR 0008).

## Considered options

- Keep the shared vocabulary and grow it.
- Shared vocabulary plus a host-specific escape hatch (`providers.<name>.tools`).
- `tools.builtin` keyed by provider, in each host's own names (chosen).
- Each host's tools only under `spec.providers.<name>.tools`, with `tools.builtin` removed.

## Decision outcome

Chosen option: "`tools.builtin` keyed by provider, in each host's own names". The definition says exactly what each host will get, every tool a host has can be named, and the provider that knows the host checks the names. MCP stays shared, because there every host does follow one standard.

```yaml
spec:
  tools:
    builtin:
      claude-agent-sdk: [Bash, Read, TodoWrite]
      managed-agents: [bash, read]
      gitagent: [exec, write_stdin, read_file]
    mcp:
      - ref: github
  permissions:
    ask:
      mcp: [github/create_issue]
      builtin:
        claude-agent-sdk: [Bash]
        managed-agents: [bash]
```

- **Shape.** `spec.tools.builtin` maps a provider name to a list of that host's tool names. The keys are provider names, not placements: `claude-agent-sdk` covers `process` and `docker`, and `managed-agents` covers `cloud` and `self-hosted`.
- **The provider owns the names.** Each provider publishes the built-in tools of the runtime version it pins, and its documentation page lists them. A name the provider doesn't know fails validation, and so plan, with the provider's list in the error. A tool from a runtime newer than the one Solaria was tested with needs a newer Solaria. An unknown provider key fails validation too.
- **No list for a target's provider.** If an agent deploys through a target whose provider has no key in `tools.builtin`, it runs there without built-in tools, with only its MCP servers and whatever the host always offers. When the agent lists tools for other providers, plan warns, so a forgotten list doesn't go unnoticed. An explicit `[]` gives no tools without a warning, and so does an agent with no lists at all, which uses no built-in tools anywhere.
- **`permissions.ask` is split by kind,** mirroring `tools`. `ask.mcp` is one shared list of `server/tool` names. `ask.builtin` is keyed by provider, and each list must be a subset of that provider's `tools.builtin` list. A host without approvals in unattended runs still denies these tools, and plan says so (ADR 0004).
- **Target narrowing stays a plain list.** A Target has one provider, so `spec.overrides.<agent>.tools.builtin` is a list in that provider's names and must be a subset of the agent's list for it. An empty list removes them all, as today. For the same reason, `spec.overrides.<agent>.permissions.ask` takes `mcp` and a plain `builtin` list.
- **Digests.** `resolve.Definition` keeps the whole map, every provider's list, the same way it keeps every provider's passthrough fields. So an agent still has one digest in every target, and adding or changing one provider's list changes the agent's digest everywhere, which apply then rolls out. `Tools.Builtin` changes type and `Permissions.Ask` changes shape, so `resolve.Format` is bumped and every digest changes once. ADR 0008 records the new format.
- **Providers stop translating.** The mappings in each provider (`builtinTools`) and gitagent's fallback from `glob` and `grep` to `shell` are removed. A provider still adds what its host needs for other fields, such as Claude Code's `Skill` tool when the agent has skills, and gitagent still turns on `skill` and `todo` for every run.
- **Migration.** A breaking change, like ADR 0022. A document that uses a plain list for `tools.builtin` or `permissions.ask` fails to load. The error lists, for every provider, the names today's mapping gives, ready to paste in.

### Consequences

- Good, because every built-in tool a host offers can be enabled, and new hosts such as `pi` or `opencode` bring their own tools without a vocabulary decision.
- Good, because the definition names exactly what each host gets, with no hidden mapping: gitagent's `shell` was two tools, and `glob` meant `shell`.
- Good, because the provider that knows its host validates the names, so a typo still fails before apply.
- Bad, because an agent for several providers lists its tools once per provider, and keeping the lists in step is up to the author.
- Bad, because every digest changes once, and every existing definition with built-in tools or approvals has to be edited.
- Bad, because a tool added in a newer host runtime can't be used until Solaria's provider knows it.

### Confirmation

- Each provider's tests check its published tool list against the names it renders, and fail when a name isn't in the list.
- A testscript covers an unknown name, an unknown provider key, a target whose provider has no list (a warning), `permissions.ask` subset errors, target narrowing, and the migration error for the old shapes.
- The `init` templates and `examples/` validate and plan with the new shape (ADR 0015).
- The provider pages under `docs/providers/` list each host's tools, and `docs/concepts.md` describes the map.

## Pros and cons of the options

### Keep the shared vocabulary and grow it

- Good, because an agent lists its tools once.
- Bad, because every new tool needs a vocabulary decision, and a tool only one host has never fits.
- Bad, because Solaria keeps defining a standard the hosts don't follow.

### Shared vocabulary plus a host-specific escape hatch

- Good, because the common case stays one list, and host-only tools become possible.
- Bad, because there are two ways to name the same tool (`shell` and `Bash`), and both mappings stay.
- Bad, because the shared names still hide what each host really gets.

### `tools.builtin` keyed by provider (chosen)

- Good, because the names are the host's own, checked by its provider, and complete.
- Good, because `tools` stays the one place to read an agent's tools, MCP included.
- Bad, because the lists repeat across providers.

### Only under `spec.providers.<name>.tools`

- Good, because host-specific fields would all live in one place.
- Bad, because an agent's tools would be split between `tools.mcp` and passthrough, and `validate` would report every agent with built-in tools as less portable, though that's now the normal case.

## More information

- [ADR 0004](0004-resource-model.md): the resource model and its shared `tools.builtin` vocabulary, which this replaces.
- [ADR 0008](0008-agent-identity.md): digests, and why provider fields are hashed for every provider.
- [ADR 0006](0006-providers-and-placements.md): providers and placements.
- Accepted 2026-12-01, with its implementation. What it settled:
  - The lists live in `internal/providers/tools`, a package of their own, because `validate` can't import the providers: their tests import `validate`. A test checks that every provider in the build has a list.
  - Claude Code's list is `BUILTIN_TOOL_NAMES` from the SDK version the provider pins, so it follows that version. Managed Agents' list is the toolset's tool config types. gitagent's is the tools it gates plus the two always on.
  - The warning for a missing list fires only when the agent lists tools for some other provider. An agent with only MCP tools would otherwise warn on every target.
  - An unknown name that differs from a known one only in case suggests it ("did you mean Bash?").
  - The definition format became `solaria.sh/definition/v2` (ADR 0008).
- Grilled 2026-12-01: tools keyed by provider in `tools.builtin`, no tools and a plan warning without a list, an unknown name fails, a hard migration error, `permissions.ask` split into `mcp` and `builtin`, and target narrowing as a plain list. Keeping the whole map in the digest follows from ADR 0008's rule that an agent has one digest everywhere.
