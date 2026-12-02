package v1alpha1

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

// ObjectMeta identifies a resource.
type ObjectMeta struct {
	// Unique name per kind. Lowercase letters, digits and
	// hyphens, starting and ending with a letter or digit, at most 63
	// characters.
	Name string `json:"name" jsonschema:"required,minLength=1,maxLength=63,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	// Labels for selecting resources, for example from a Target's
	// agents.selector.
	Labels map[string]string `json:"labels,omitempty"`
	// Notes about how the resource is operated rather than what it is, such
	// as an agent's owner, trigger or target autonomy. Keys are like label
	// keys; values are any text. They're never part of a digest or sent to
	// a host, so changing one changes nothing deployed. solaria status
	// -o json shows an agent's.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Agent declares what an agent is: its instructions, model, tools, skills and
// limits. Where it runs is decided by a Target.
type Agent struct {
	// API version of this resource.
	APIVersion string `json:"apiVersion" jsonschema:"required"`
	// Kind of this resource.
	Kind string `json:"kind" jsonschema:"required"`
	// Identifies the agent.
	Metadata ObjectMeta `json:"metadata" jsonschema:"required"`
	// Describes the agent.
	Spec AgentSpec `json:"spec" jsonschema:"required"`
}

// AgentSpec describes an agent independently of the host it runs on.
type AgentSpec struct {
	// What the agent is for. Hosts that list agents show it.
	Description string `json:"description,omitempty"`
	// Markdown files, relative to this file, joined in order to form the
	// system prompt.
	Instructions []string `json:"instructions" jsonschema:"required,minItems=1"`
	// The model the agent uses.
	Model ModelSpec `json:"model" jsonschema:"required"`
	// Tools the agent may use.
	Tools *ToolsSpec `json:"tools,omitempty"`
	// Paths to Agent Skills folders, relative to this file. Each folder
	// holds a SKILL.md.
	Skills []string `json:"skills,omitempty" jsonschema:"uniqueItems=true"`
	// Narrows how the agent may use its tools.
	Permissions *PermissionsSpec `json:"permissions,omitempty"`
	// Bounds each run of the agent.
	Limits *LimitsSpec `json:"limits,omitempty"`
	// What the agent's final answer must look like. Part of the agent's
	// identity: targets can't change it.
	Output *OutputSpec `json:"output,omitempty"`
	// Vaults whose credentials the agent may use, by reference to Vault
	// resources. Once an agent lists any, every secret its MCP servers need
	// must come from one of them, and the run gets nothing else.
	Vaults []VaultRef `json:"vaults,omitempty"`
	// The folder the agent works on, and whether it may change it. Each
	// target says which folder, in spec.inputs.workspace.
	Workspace *WorkspaceSpec `json:"workspace,omitempty"`
	// Fields passed unchanged to one provider, keyed by provider name. Using
	// them makes the agent less portable, and validate reports it.
	Providers map[string]map[string]any `json:"providers,omitempty"`
}

// WorkspaceSpec is what an agent may do to its workspace.
type WorkspaceSpec struct {
	// read-write (the default) or read-only. A placement that can't keep
	// the workspace read-only fails plan rather than ignore it.
	Access Access `json:"access,omitempty"`
}

// Access is what an agent may do to one of its inputs.
type Access string

// Access modes.
const (
	AccessReadWrite Access = "read-write"
	AccessReadOnly  Access = "read-only"
)

// OutputSpec says what the agent's final answer must look like.
type OutputSpec struct {
	// The JSON Schema (draft 2020-12) the agent's final answer must match:
	// either a path to a JSON or YAML file, relative to this file, or the
	// schema itself, written in YAML. Its root must be an object schema,
	// since the answer is one JSON object. Plan fails on a host that can't
	// enforce it.
	Schema OutputSchema `json:"schema" jsonschema:"required"`
}

// OutputSchema is a JSON Schema given either as a file path or inline.
// Exactly one of File and Inline is set.
type OutputSchema struct {
	// File is the schema's path, relative to the agent's file, when the
	// schema was written as a string.
	File string
	// Inline is the schema, when it was written as an object.
	Inline map[string]any
}

// UnmarshalJSON reads a string as a file path and an object as an inline
// schema.
func (s *OutputSchema) UnmarshalJSON(b []byte) error {
	*s = OutputSchema{}
	switch t := bytes.TrimSpace(b); {
	case len(t) > 0 && t[0] == '"':
		return json.Unmarshal(t, &s.File)
	case len(t) > 0 && t[0] == '{':
		return json.Unmarshal(t, &s.Inline)
	default:
		return errors.New("must be a file path or a JSON Schema object")
	}
}

// MarshalJSON writes the schema back the way it was given.
func (s OutputSchema) MarshalJSON() ([]byte, error) {
	if s.Inline != nil {
		return json.Marshal(s.Inline)
	}
	return json.Marshal(s.File)
}

// ModelSpec selects a model as provider:model strings.
type ModelSpec struct {
	// Preferred model, as provider:model, for example
	// anthropic:claude-sonnet-5-5.
	Preferred string `json:"preferred" jsonschema:"required,pattern=^[a-z][a-z0-9-]*:[^ ]+$"`
	// Fallback models, tried in order on hosts that support fallback.
	Fallback []ModelRef `json:"fallback,omitempty"`
	// How much reasoning the model should spend. Providers map it to the
	// closest setting their host has.
	Effort Effort `json:"effort,omitempty"`
}

// ModelRef is a model as provider:model.
type ModelRef string

// Effort is a reasoning effort level.
type Effort string

// Effort levels.
const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
	EffortXHigh  Effort = "xhigh"
	EffortMax    Effort = "max"
)

// ToolsSpec lists the tools an agent may use. Tools not listed are not
// available.
type ToolsSpec struct {
	// Built-in tools, by provider, in each host's own names, such as
	// claude-agent-sdk: [Bash, Read] and managed-agents: [bash, read]. Each
	// provider's page lists its host's tools, and a name the host doesn't
	// have fails validation. In a target whose provider has no list here,
	// the agent gets no built-in tools, and plan warns; [] gives none
	// without the warning (ADR 0023).
	Builtin BuiltinTools `json:"builtin,omitempty"`
	// MCP servers the agent uses, by reference to McpServer resources.
	MCP []MCPToolRef `json:"mcp,omitempty"`
}

// BuiltinTools maps a provider name, such as claude-agent-sdk, to built-in
// tools in its host's own names.
type BuiltinTools map[string][]string

// MCPToolRef references an McpServer and narrows which of its tools the agent
// may call.
type MCPToolRef struct {
	// Name of an McpServer resource.
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
	// The server's tools this agent may call. When omitted, every tool the
	// server offers is allowed.
	AllowTools []string `json:"allowTools,omitempty" jsonschema:"minItems=1,uniqueItems=true"`
}

// PermissionsSpec narrows how the agent may use its tools.
type PermissionsSpec struct {
	// Tools that need a person's approval before each call. On hosts
	// without approvals in unattended runs, these tools are denied, and plan
	// says so.
	Ask *AskSpec `json:"ask,omitempty"`
}

// AskSpec lists the tools that need approval, split like spec.tools.
type AskSpec struct {
	// MCP tools, as server/tool, out of spec.tools.mcp.
	MCP []string `json:"mcp,omitempty" jsonschema:"uniqueItems=true"`
	// Built-in tools, by provider, in each host's own names. Each list is
	// a subset of that provider's spec.tools.builtin.
	Builtin BuiltinTools `json:"builtin,omitempty"`
}

// LimitsSpec bounds each run of an agent.
type LimitsSpec struct {
	// Most model calls in one run.
	MaxTurns int `json:"maxTurns,omitempty" jsonschema:"minimum=1"`
	// Longest a run may take, as a duration such as 30m or 1h30m.
	Timeout string `json:"timeout,omitempty" jsonschema:"pattern=^([0-9]+(h|m|s))+$"`
	// Most tokens one run may use: input, output and cache tokens, as the
	// host reports them. A run that goes over stops with error_max_tokens.
	MaxTokens int64 `json:"maxTokens,omitempty" jsonschema:"minimum=1"`
	// Most one run may cost, in US dollars, by the host's own estimate. A
	// run that goes over stops with error_max_budget_usd.
	MaxBudgetUSD float64 `json:"maxBudgetUsd,omitempty" jsonschema:"exclusiveMinimum=0"`
}

// Target binds agents to a provider and placement, and says which
// sandboxes they get there and how their secrets and telemetry are set up.
type Target struct {
	// API version of this resource.
	APIVersion string `json:"apiVersion" jsonschema:"required"`
	// Kind of this resource.
	Kind string `json:"kind" jsonschema:"required"`
	// Identifies the target.
	Metadata ObjectMeta `json:"metadata" jsonschema:"required"`
	// Describes the target.
	Spec TargetSpec `json:"spec" jsonschema:"required"`
}

// TargetSpec describes where and how agents run.
type TargetSpec struct {
	// Who runs the agent loop, for example gitagent or managed-agents.
	Provider string `json:"provider" jsonschema:"required,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	// Where the provider's sandbox lives, for example docker, cloud or
	// self-hosted.
	Placement string `json:"placement" jsonschema:"required,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	// Which agents this target receives. When omitted, it receives
	// every agent.
	Agents *AgentSelection `json:"agents,omitempty"`
	// The Environments the agents' tools run in. Each entry gives one
	// Environment to the agents its selector matches, and the entry without
	// a selector is the default for every other agent. When omitted, every
	// agent gets the built-in sandbox: the sandbox base image, with network
	// access limited to the hosts the agents need.
	Environments []EnvironmentAssignment `json:"environments,omitempty" jsonschema:"minItems=1"`
	// Where secret values are read from when applying.
	Secrets *SecretsSpec `json:"secrets,omitempty"`
	// Where agents send OpenTelemetry data.
	Telemetry *TelemetrySpec `json:"telemetry,omitempty"`
	// Where agents' inputs come from in this target.
	Inputs *InputsSpec `json:"inputs,omitempty"`
	// Where Solaria keeps this target's state: what it deployed, and
	// the lock that stops two applies at once. When omitted, state is a
	// local file under .solaria/state, which suits personal targets;
	// a shared target needs state everyone who applies it can reach.
	State *StateSpec `json:"state,omitempty"`
	// The Routines this target runs, by reference (ADR 0024). A target
	// runs only the routines it lists, and none when this is omitted, so a
	// team's schedule runs from the one target that lists it. Each
	// routine's agent must be one this target receives, and the target's
	// provider must be able to schedule runs.
	Routines []RoutineRef `json:"routines,omitempty"`
	// Changes to agents in this target only, keyed by agent name.
	Overrides map[string]AgentOverride `json:"overrides,omitempty"`
	// Settings for the target's provider, keyed by provider name, such
	// as the platform gitagent builds images for. Each provider documents
	// its own settings. They describe the host, not the agents, so they
	// aren't part of any agent's digest.
	Providers map[string]map[string]any `json:"providers,omitempty"`
}

// EnvironmentAssignment gives an Environment to some of a target's agents.
type EnvironmentAssignment struct {
	// The name of the Environment.
	Ref string `json:"ref" jsonschema:"required,minLength=1,maxLength=63,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	// Which of the target's agents get this Environment. At most one entry
	// may omit it; that entry is the default, for the agents no other entry
	// selects.
	Agents *AgentSelection `json:"agents,omitempty"`
}

// Environment is a reusable sandbox: the packages, network, resources and
// isolation an agent's tools run with. Targets assign Environments to
// their agents, and the target's placement decides how one is built: an
// image for docker, srt settings for process, a Managed Agents environment
// for managed-agents. It isn't part of any agent's digest.
type Environment struct {
	// API version of this resource.
	APIVersion string `json:"apiVersion" jsonschema:"required"`
	// Kind of this resource.
	Kind string `json:"kind" jsonschema:"required"`
	// Identifies the Environment. The name default is reserved for the
	// built-in sandbox.
	Metadata ObjectMeta `json:"metadata" jsonschema:"required"`
	// Describes the sandbox.
	Spec SandboxSpec `json:"spec" jsonschema:"required"`
}

// StateSpec says where a target's state is kept. It describes where
// Solaria works, not the agents, so it isn't part of any digest.
type StateSpec struct {
	// Keeps the state in Azure Blob Storage, as one blob per target
	// holding the same JSON as a local state file. The lock is a lease on
	// that blob, renewed while a command runs, so a stopped run's lock
	// expires within a minute. Credentials come from the Azure credential
	// chain (environment variables, workload identity, managed identity, or
	// an Azure CLI login), never from project files; they need read and
	// write access to blobs in the container, such as the Storage Blob Data
	// Contributor role.
	AzureBlob *AzureBlobState `json:"azureBlob,omitempty" jsonschema:"required"`
}

// AzureBlobState is a container in an Azure storage account that holds
// state blobs.
type AzureBlobState struct {
	// The storage account's name, as in <account>.blob.core.windows.net.
	Account string `json:"account" jsonschema:"required,minLength=3,maxLength=24,pattern=^[a-z0-9]+$"`
	// The container that holds the state. Solaria doesn't create it.
	Container string `json:"container" jsonschema:"required,minLength=3,maxLength=63,pattern=^[a-z0-9](-?[a-z0-9])+$"`
	// A folder in the container for this project's state, such as
	// solaria/reviewers, so several projects can share a container. The blob
	// is <prefix>/<target>.json, or <target>.json without one.
	Prefix string `json:"prefix,omitempty" jsonschema:"pattern=^[A-Za-z0-9_-][A-Za-z0-9_.-]*(/[A-Za-z0-9_-][A-Za-z0-9_.-]*)*/?$"`
}

// IsDockerfilePath tells a Dockerfile path in sandbox.image from an image
// reference such as ghcr.io/org/image:tag.
func IsDockerfilePath(image string) bool {
	if image == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(image))
	return strings.HasPrefix(image, "./") || strings.HasPrefix(image, "../") || filepath.IsAbs(image) ||
		base == "dockerfile" || strings.HasSuffix(base, ".dockerfile")
}

// AgentSelection selects agents.
type AgentSelection struct {
	// Matches agents by label.
	Selector LabelSelector `json:"selector" jsonschema:"required"`
}

// LabelSelector matches resources by label.
type LabelSelector struct {
	// Selects resources that have all these labels.
	MatchLabels map[string]string `json:"matchLabels" jsonschema:"required,minProperties=1"`
}

// InputsSpec binds the inputs agents declare to sources in one
// target. It describes the place, so it isn't part of any digest.
type InputsSpec struct {
	// The folder agents work on.
	Workspace *WorkspaceInput `json:"workspace,omitempty"`
	// Values for the variables of the setup steps in the Environments this
	// target uses.
	Setup *SetupInput `json:"setup,omitempty"`
}

// SetupInput sets the variables of setup steps for one target.
type SetupInput struct {
	// Variables to set, each a plain value or a secret. Each one replaces
	// the variable of that name in every setup step of every Environment
	// this target uses, and some step must declare it.
	Env []KeyValue `json:"env" jsonschema:"required,minItems=1"`
}

// WorkspaceInput says which folder is the workspace.
type WorkspaceInput struct {
	// A folder on the machine that runs the agent, relative to this file or
	// absolute. When omitted, it's the folder the run starts in. Only
	// placements that run on this machine take it.
	Path string `json:"path,omitempty" jsonschema:"minLength=1"`
}

// SandboxSpec describes a sandbox in a form every placement understands.
type SandboxSpec struct {
	// Packages to install, by package manager, in each manager's own pin
	// syntax.
	Packages *PackagesSpec `json:"packages,omitempty"`
	// Outbound network access. When omitted, access is limited to
	// the hosts the agents need.
	Network *NetworkSpec `json:"network,omitempty"`
	// Memory and disk caps, where the placement allows them.
	Resources *ResourcesSpec `json:"resources,omitempty"`
	// Replaces the generated sandbox image: a container image reference, or
	// a path to a Dockerfile relative to this file. Only container
	// placements accept it.
	Image string `json:"image,omitempty" jsonschema:"minLength=1"`
	// Wraps each run in an OS-level sandbox, on placements that don't have
	// one of their own. srt runs the process placement's launcher inside
	// Anthropic's sandbox-runtime, which must be installed: writes are
	// limited to the run's scratch folders and the inputs the agent may
	// write, and the network to the hosts the agents need. macOS and Linux
	// only.
	Isolation Isolation `json:"isolation,omitempty"`
	// Steps that prepare the workspace before the agent starts, such as
	// cloning a repository or installing its dependencies. They run in
	// order, on every run, each with sh -e in the workspace, and a step
	// that fails stops the run before the agent starts. Steps aren't
	// undone after a run, so a step should cope with what it left in the
	// workspace last time.
	Setup []SetupStep `json:"setup,omitempty"`
}

// SetupStep is one step that prepares the workspace before a run.
type SetupStep struct {
	// Name of the step, unique in the Environment. Errors and plans name
	// it.
	Name string `json:"name" jsonschema:"required,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$,maxLength=63"`
	// The script the step runs with sh -e, in the workspace. Its output
	// goes to the run's stderr, not to the agent.
	Run string `json:"run" jsonschema:"required,minLength=1"`
	// Variables the step gets, on top of the run's base environment (PATH,
	// HOME and the like). It gets no other secret: neither the run's nor
	// another step's.
	Env []SetupVar `json:"env,omitempty"`
}

// SetupVar is a variable of a setup step: a plain value, a secret, or
// neither, in which case every target that uses the Environment must set
// it in spec.inputs.setup.env.
type SetupVar struct {
	// Name of the variable.
	Name string `json:"name" jsonschema:"required,pattern=^[A-Za-z_][A-Za-z0-9_]*$"`
	// Value, when it isn't secret. It's a default that a target can
	// replace.
	Value string `json:"value,omitempty"`
	// Name of a secret in the target's secret source, in
	// UPPER_SNAKE_CASE. Its value is never stored by Solaria.
	SecretRef string `json:"secretRef,omitempty" jsonschema:"pattern=^[A-Z_][A-Z0-9_]*$"`
}

// Isolation is an OS-level sandbox around a run.
type Isolation string

// Isolations.
const (
	IsolationSRT Isolation = "srt"
)

// PackagesSpec lists packages per package manager.
type PackagesSpec struct {
	// APT packages.
	APT []string `json:"apt,omitempty" jsonschema:"uniqueItems=true"`
	// Cargo crates.
	Cargo []string `json:"cargo,omitempty" jsonschema:"uniqueItems=true"`
	// Ruby gems.
	Gem []string `json:"gem,omitempty" jsonschema:"uniqueItems=true"`
	// Go modules, installed with go install.
	Go []string `json:"go,omitempty" jsonschema:"uniqueItems=true"`
	// npm packages, installed globally.
	NPM []string `json:"npm,omitempty" jsonschema:"uniqueItems=true"`
	// pip packages.
	Pip []string `json:"pip,omitempty" jsonschema:"uniqueItems=true"`
}

// NetworkSpec controls outbound network access.
type NetworkSpec struct {
	// limited (only allowed hosts) or unrestricted.
	Mode NetworkMode `json:"mode,omitempty"`
	// Extra hosts the sandbox may reach in limited mode.
	Allow []string `json:"allow,omitempty" jsonschema:"uniqueItems=true"`
	// Allows the package managers' registries in limited mode.
	PackageManagers bool `json:"packageManagers,omitempty"`
}

// NetworkMode is a sandbox network mode.
type NetworkMode string

// Network modes.
const (
	NetworkLimited      NetworkMode = "limited"
	NetworkUnrestricted NetworkMode = "unrestricted"
)

// ResourcesSpec caps sandbox resources.
type ResourcesSpec struct {
	// Memory cap, such as 8Gi.
	Memory string `json:"memory,omitempty" jsonschema:"pattern=^[0-9]+(Ki|Mi|Gi|Ti)?$"`
	// Disk cap, such as 10Gi.
	Disk string `json:"disk,omitempty" jsonschema:"pattern=^[0-9]+(Ki|Mi|Gi|Ti)?$"`
}

// SecretsSpec says where secret values come from.
type SecretsSpec struct {
	// env (the process environment) or dotenv (a .env file).
	Source SecretSource `json:"source" jsonschema:"required"`
	// Path of the dotenv file, relative to this file. Defaults to .env.
	Path string `json:"path,omitempty" jsonschema:"minLength=1"`
}

// SecretSource is where secret values are read from.
type SecretSource string

// Secret sources.
const (
	SecretsEnv    SecretSource = "env"
	SecretsDotenv SecretSource = "dotenv"
)

// TelemetrySpec says where agents send OpenTelemetry data.
type TelemetrySpec struct {
	// URL of an OTLP receiver, such as http://localhost:4318.
	Endpoint string `json:"endpoint" jsonschema:"required,format=uri"`
	// OTLP protocol. Defaults to http/protobuf.
	Protocol OTLPProtocol `json:"protocol,omitempty"`
	// Headers sent with every export.
	Headers []KeyValue `json:"headers,omitempty"`
	// Resource attributes added to everything the agents export, such as
	// service.namespace to tell projects apart. They can't replace the
	// attributes Solaria sets: gen_ai.agent.*, service.name,
	// service.version and solaria.* keys fail validation.
	ResourceAttributes map[string]string `json:"resourceAttributes,omitempty"`
}

// OTLPProtocol is an OTLP transport protocol.
type OTLPProtocol string

// OTLP protocols.
const (
	OTLPGRPC         OTLPProtocol = "grpc"
	OTLPHTTPProtobuf OTLPProtocol = "http/protobuf"
)

// AgentOverride changes an agent in one target.
type AgentOverride struct {
	// Model fields to replace.
	Model *ModelOverride `json:"model,omitempty"`
	// Tools to take away in this target. An override can only narrow
	// the agent's tools: validate fails on one that adds a tool.
	Tools *ToolsOverride `json:"tools,omitempty"`
	// Permissions to tighten in this target.
	Permissions *PermissionsOverride `json:"permissions,omitempty"`
	// Limits to replace.
	Limits *LimitsSpec `json:"limits,omitempty"`
	// Workspace access to narrow in this target: an override can make
	// a read-write workspace read-only, never the reverse.
	Workspace *WorkspaceSpec `json:"workspace,omitempty"`
	// Providers fields to merge over the agent's own.
	Providers map[string]map[string]any `json:"providers,omitempty"`
}

// ToolsOverride narrows an agent's tools in one target, for example so
// a shadow stage only reads.
type ToolsOverride struct {
	// Built-in tools to keep, in this target's provider's names, out of
	// the agent's spec.tools.builtin list for that provider. Tools the agent
	// has but this list leaves out are removed here; an empty list removes
	// them all. Naming a tool the agent doesn't have is an error.
	Builtin []string `json:"builtin,omitempty" jsonschema:"uniqueItems=true"`
	// MCP servers whose tools to narrow. Servers the agent uses but this
	// list doesn't name are unchanged; a server the agent doesn't use is an
	// error.
	MCP []MCPToolOverride `json:"mcp,omitempty"`
}

// MCPToolOverride narrows the tools of one MCP server the agent uses.
type MCPToolOverride struct {
	// Name of an McpServer the agent references in spec.tools.mcp.
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
	// The server's tools this agent may call here. When the agent has its
	// own allowTools for the server, this must be a subset of it.
	AllowTools []string `json:"allowTools" jsonschema:"required,minItems=1,uniqueItems=true"`
}

// PermissionsOverride tightens an agent's permissions in one target.
type PermissionsOverride struct {
	// Tools to add to the agent's permissions.ask. The agent's own entries
	// stay.
	Ask *AskOverride `json:"ask,omitempty"`
}

// AskOverride lists tools to add to an agent's permissions.ask in one
// target.
type AskOverride struct {
	// MCP tools, as server/tool, out of the agent's tools in this target.
	MCP []string `json:"mcp,omitempty" jsonschema:"uniqueItems=true"`
	// Built-in tools, in this target's provider's names, out of the agent's
	// tools in this target.
	Builtin []string `json:"builtin,omitempty" jsonschema:"uniqueItems=true"`
}

// ModelOverride replaces some of an agent's model fields.
type ModelOverride struct {
	// Preferred model, as provider:model.
	Preferred string `json:"preferred,omitempty" jsonschema:"pattern=^[a-z][a-z0-9-]*:[^ ]+$"`
	// Fallback models, replacing the agent's list.
	Fallback []ModelRef `json:"fallback,omitempty"`
	// Effort level.
	Effort Effort `json:"effort,omitempty"`
}

// McpServer is a reusable MCP server definition, in a subset of the MCP
// Registry server.json shape.
type McpServer struct {
	// API version of this resource.
	APIVersion string `json:"apiVersion" jsonschema:"required"`
	// Kind of this resource.
	Kind string `json:"kind" jsonschema:"required"`
	// Identifies the server.
	Metadata ObjectMeta `json:"metadata" jsonschema:"required"`
	// Describes how to reach the server.
	Spec McpServerSpec `json:"spec" jsonschema:"required"`
}

// McpServerSpec offers one or more ways to reach an MCP server. Each provider
// picks one its placement supports.
type McpServerSpec struct {
	// Description of the server.
	Description string `json:"description,omitempty"`
	// Packages that run the server locally, inside the sandbox, over stdio.
	Packages []MCPPackage `json:"packages,omitempty" jsonschema:"minItems=1"`
	// Endpoints to connect to.
	Remotes []MCPRemote `json:"remotes,omitempty" jsonschema:"minItems=1"`
}

// MCPPackage is a server package to install and run.
type MCPPackage struct {
	// Package registry: npm or pypi.
	RegistryType RegistryType `json:"registryType" jsonschema:"required"`
	// Package name in its registry.
	Identifier string `json:"identifier" jsonschema:"required,minLength=1"`
	// Exact package version.
	Version string `json:"version" jsonschema:"required,minLength=1"`
	// Transport the package speaks.
	Transport MCPPackageTransport `json:"transport" jsonschema:"required"`
	// Arguments passed to the server when it starts.
	PackageArguments []MCPArgument `json:"packageArguments,omitempty"`
	// Environment variables set for the server process.
	EnvironmentVariables []KeyValue `json:"environmentVariables,omitempty"`
}

// RegistryType is a package registry.
type RegistryType string

// Package registries supported in v1alpha1.
const (
	RegistryNPM  RegistryType = "npm"
	RegistryPyPI RegistryType = "pypi"
)

// MCPPackageTransport is the transport a package speaks.
type MCPPackageTransport struct {
	// Always stdio.
	Type string `json:"type" jsonschema:"required,enum=stdio"`
}

// MCPArgument is one argument passed to a server package.
type MCPArgument struct {
	// positional or named.
	Type ArgumentType `json:"type" jsonschema:"required"`
	// Name of a named argument, such as --port.
	Name string `json:"name,omitempty" jsonschema:"minLength=1"`
	// Value of the argument.
	Value string `json:"value" jsonschema:"required"`
}

// ArgumentType is how an argument is passed.
type ArgumentType string

// Argument types.
const (
	ArgumentPositional ArgumentType = "positional"
	ArgumentNamed      ArgumentType = "named"
)

// MCPRemote is a server endpoint.
type MCPRemote struct {
	// Remote transport: streamable-http or sse.
	Type RemoteType `json:"type" jsonschema:"required"`
	// URL of the endpoint.
	URL string `json:"url" jsonschema:"required,format=uri"`
	// Headers sent with every request.
	Headers []KeyValue `json:"headers,omitempty"`
	// OAuth says the server signs users in with MCP OAuth. Each target
	// signs in with solaria mcp login, and a Vault credential with oauth
	// grants the sign-in to agents; no token goes in the configuration
	// (ADR 0025). The remote can't also send an Authorization header.
	OAuth *RemoteOAuth `json:"oauth,omitempty"`
}

// RemoteOAuth is how a target signs in to a remote with MCP OAuth. Most
// servers need no fields: oauth: {}.
type RemoteOAuth struct {
	// Scopes to ask for. Empty means those the server's metadata
	// advertises.
	Scopes []string `json:"scopes,omitempty" jsonschema:"uniqueItems=true"`
	// Client ID registered with the server's authorization server. Empty
	// means Solaria's client ID metadata document, where the authorization
	// server accepts one, or else dynamic client registration.
	ClientID string `json:"clientId,omitempty"`
}

// RemoteType is a remote MCP transport.
type RemoteType string

// Remote transports.
const (
	RemoteStreamableHTTP RemoteType = "streamable-http"
	RemoteSSE            RemoteType = "sse"
)

// KeyValue is a named value, given inline or as a reference to a secret. Set
// exactly one of value and secretRef.
type KeyValue struct {
	// Name of the header or variable.
	Name string `json:"name" jsonschema:"required,minLength=1"`
	// Value, when it isn't secret.
	Value string `json:"value,omitempty"`
	// Name of a secret in the target's secret source, in
	// UPPER_SNAKE_CASE. Its value is never stored by Solaria.
	SecretRef string `json:"secretRef,omitempty" jsonschema:"pattern=^[A-Z_][A-Z0-9_]*$"`
}

// VaultRef references a Vault resource.
type VaultRef struct {
	// Name of a Vault resource.
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
}

// Vault is a set of credentials that agents use by reference. A credential
// says what it unlocks; its value comes from the target's secret
// source when the agent runs, and is never written to a Vault.
type Vault struct {
	// API version of this resource.
	APIVersion string `json:"apiVersion" jsonschema:"required"`
	// Kind of this resource.
	Kind string `json:"kind" jsonschema:"required"`
	// Identifies the vault.
	Metadata ObjectMeta `json:"metadata" jsonschema:"required"`
	// Lists the vault's credentials.
	Spec VaultSpec `json:"spec" jsonschema:"required"`
}

// VaultSpec lists a vault's credentials.
type VaultSpec struct {
	// Description of the vault.
	Description string `json:"description,omitempty"`
	// Credentials in the vault, each with a unique name.
	Credentials []Credential `json:"credentials" jsonschema:"required,minItems=1"`
}

// Credential is one secret, or one MCP OAuth sign-in, and what it unlocks.
// Set exactly one of secretRef and oauth.
type Credential struct {
	// Name of the credential, unique in the vault.
	Name string `json:"name" jsonschema:"required,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$,maxLength=63"`
	// Name of the secret that holds the value, in the target's secret
	// source (a variable or a dotenv entry).
	SecretRef string `json:"secretRef,omitempty" jsonschema:"pattern=^[A-Z_][A-Z0-9_]*$"`
	// Grants the target's MCP OAuth sign-in to an McpServer whose remote
	// declares oauth. The tokens come from solaria mcp login, never from
	// the configuration (ADR 0025).
	OAuth *CredentialOAuth `json:"oauth,omitempty"`
	// What the credential unlocks: an MCP server, or an environment
	// variable of the run.
	For CredentialTarget `json:"for" jsonschema:"required"`
}

// CredentialTarget says what a credential unlocks. Set exactly one field.
type CredentialTarget struct {
	// An MCP server that uses this secret in a header or a package
	// variable, by reference to an McpServer resource.
	MCPServer *ServerRef `json:"mcpServer,omitempty"`
	// An environment variable the run gets, set to the secret's value.
	Env string `json:"env,omitempty" jsonschema:"pattern=^[A-Z_][A-Z0-9_]*$"`
}

// CredentialOAuth grants a target's MCP OAuth sign-in. It has no fields:
// oauth: {}.
type CredentialOAuth struct{}

// ServerRef references an McpServer resource.
type ServerRef struct {
	// Name of an McpServer resource.
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
}

// RoutineRef references a Routine resource.
type RoutineRef struct {
	// Name of a Routine resource.
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
}

// Routine runs an agent on a schedule, in the targets that list it (ADR
// 0024). Each run starts the agent with the routine's task. The host keeps
// the schedule: a target whose provider can't schedule runs fails plan.
type Routine struct {
	// API version of this resource.
	APIVersion string `json:"apiVersion" jsonschema:"required"`
	// Kind of this resource.
	Kind string `json:"kind" jsonschema:"required"`
	// Identifies the routine.
	Metadata ObjectMeta `json:"metadata" jsonschema:"required"`
	// What runs, and when.
	Spec RoutineSpec `json:"spec" jsonschema:"required"`
}

// RoutineSpec is what a routine runs, and when.
type RoutineSpec struct {
	// Description of the routine.
	Description string `json:"description,omitempty"`
	// The agent each run starts.
	Agent AgentRef `json:"agent" jsonschema:"required"`
	// When the routine runs.
	Schedule Schedule `json:"schedule" jsonschema:"required"`
	// The message that starts each run.
	Task Task `json:"task" jsonschema:"required"`
	// Fields passed unchanged to one provider, keyed by provider name, such
	// as a host's policy for missed runs. Each provider documents its own.
	// Using them makes the routine less portable, and validate reports it.
	Providers map[string]map[string]any `json:"providers,omitempty"`
}

// AgentRef references an Agent resource.
type AgentRef struct {
	// Name of an Agent resource.
	Ref string `json:"ref" jsonschema:"required,minLength=1"`
}

// Schedule is when a routine runs: a cron expression in a timezone.
type Schedule struct {
	// A 5-field POSIX cron expression: minute, hour, day of month, month and
	// day of week, each a number, *, a list (1,15), a range (9-17) or a step
	// (*/15). Day of week is 0 to 7, where 0 and 7 are Sunday. Seconds,
	// years, L, W, #, ? and shortcuts such as @daily aren't accepted, since
	// a host may not take them.
	Cron string `json:"cron" jsonschema:"required,minLength=1"`
	// The IANA timezone the expression is read in, such as
	// America/Sao_Paulo or UTC, so the schedule means the same on every
	// machine.
	Timezone string `json:"timezone" jsonschema:"required,minLength=1"`
}

// Task is the message that starts each run of a routine: text, or a
// Markdown file. Set exactly one.
type Task struct {
	// The message itself.
	Text string `json:"text,omitempty" jsonschema:"minLength=1"`
	// A Markdown file holding the message, relative to this file.
	File string `json:"file,omitempty" jsonschema:"minLength=1"`
}
