# Architecture decision records

Each significant design decision is recorded here using [MADR](https://adr.github.io/madr/). Copy [template.md](template.md) to propose a new one.

| # | Decision | Status |
|---|---|---|
| [0001](0001-record-architecture-decisions.md) | Record architecture decisions | accepted |
| [0002](0002-control-plane-not-agent-framework.md) | A control plane, not an agent framework | accepted |
| [0003](0003-go-apache-2-and-distribution.md) | Go, Apache-2.0 and distribution | accepted |
| [0004](0004-resource-model.md) | Resource model: envelope, kinds, references, provider passthrough | accepted |
| [0005](0005-mcp-server-follows-server-json.md) | McpServer follows the MCP Registry `server.json` shape | accepted |
| [0006](0006-providers-and-placements.md) | Providers and placements; "local" is an environment | accepted |
| [0007](0007-portable-sandbox-is-packages.md) | The portable sandbox is a package list | accepted |
| [0008](0008-agent-identity.md) | Agent identity: logical ID, two digests, host binding | accepted |
| [0009](0009-state.md) | State: local per environment, locking, backend interface | accepted |
| [0010](0010-promotion-policy-out-of-scope.md) | Promotion and autonomy policy are out of scope | accepted |
| [0011](0011-managed-agents-provider-calls-the-api.md) | The `managed-agents` provider calls the API directly | accepted |
| [0012](0012-environment-level-host-objects.md) | Environment-level host objects | accepted |
| [0013](0013-lock-file-pins-digests.md) | A committed lock file pins each environment's digests | accepted |
| [0014](0014-process-placement-and-claude-agent-sdk.md) | Local agent loops: a hermetic `process` placement and the `claude-agent-sdk` provider | accepted |
| [0015](0015-project-scaffolding-and-editor-support.md) | Project scaffolding and editor support | accepted |
| [0016](0016-vault-scoped-credentials.md) | A Vault resource scopes credentials to the agents that reference it | accepted |
| [0017](0017-run-inputs.md) | Run inputs: agents declare a workspace and repositories, environments bind them | accepted |
| [0018](0018-plan-json-and-saved-plans.md) | A documented plan JSON, and saved plans that apply only what was reviewed | accepted |
| [0019](0019-agent-output-schema.md) | An agent can declare the JSON its answer must match | accepted |
| [0020](0020-targets-and-environments.md) | Targets bind agents to hosts; an Environment is a reusable sandbox | accepted |
| [0021](0021-self-hosted-worker-runs-stdio-mcp-servers.md) | The Managed Agents self-hosted worker runs stdio MCP servers and serves their tools | accepted |
| [0022](0022-environment-setup-steps.md) | Environments run setup steps before the agent starts; repositories stop being a primitive | accepted |
| [0023](0023-provider-native-builtin-tools.md) | Built-in tools use each host's own names, listed per provider | accepted |
| [0024](0024-routines.md) | A Routine runs an agent on a schedule, in the targets that list it | accepted |
| [0025](0025-mcp-oauth-sign-in.md) | Remote MCP servers can declare MCP OAuth, and Solaria signs in per target | accepted |
| [0026](0026-openbot-provider-import-file.md) | The `openbot` provider writes an OpenBot import file and prints the steps it can't do | accepted |
| [0027](0027-claude-code-provider-agent-files.md) | The `claude-code` provider writes agent files into a person's own Claude Code | accepted |
| [0028](0028-a2a-endpoints.md) | An Endpoint lets other systems send an agent work over A2A | proposed |
| [0029](0029-docker-agent-provider.md) | The `docker-agent` provider: Docker Agent in a container, with A2A endpoints | proposed |
| [0030](0030-launcher-reports-status.md) | The `claude-agent-sdk` launcher reports its status through OSC 7501 | proposed |
| [0031](0031-herdr-placement.md) | A `herdr` placement: `process` runs on any machine Herdr reaches | proposed |
| [0033](0033-gateways.md) | A Gateway handles how callers reach an agent's endpoints | proposed |
| [0034](0034-agents-call-agents.md) | An agent names the agents it calls, and reaches them through their endpoints | proposed |

ADRs 0005–0009 were revised on 2026-11-04 with findings from the [M1 spikes](../spikes/). ADR 0008 records the digest input format since M3.
