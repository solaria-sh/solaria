// Package tools lists the built-in tools of each provider's host, so
// validate can check an agent's tools.builtin without importing the
// providers (ADR 0023). Each provider renders the names as given.
package tools

import "slices"

// claudeCode lists Claude Code's built-in tools at the SDK version
// claude-agent-sdk pins: BUILTIN_TOOL_NAMES in
// @anthropic-ai/claude-agent-sdk's sdk.d.ts at
// claudeagentsdk.DefaultNodeVersion. Update it when that changes.
var claudeCode = []string{
	"Agent", "Artifact", "AskUserQuestion", "Bash", "ClaudeDesign",
	"CronCreate", "CronDelete", "CronList", "Edit", "EndConversation",
	"EnterPlanMode", "EnterWorktree", "ExitPlanMode", "ExitWorktree", "Glob",
	"Grep", "ListAgents", "ListMcpResourcesTool", "LSP", "Monitor",
	"NotebookEdit", "OfferChromeSetup", "PowerShell", "Projects",
	"propose_skills", "ProposeGoal", "PushNotification", "Read",
	"ReadMcpResourceDirTool", "ReadMcpResourceTool", "ReadNotifications",
	"RemoteTrigger", "ReportFindings", "ScheduleWakeup", "SendFeedback",
	"SendMessage", "SendUserFile", "SendUserMessage", "ShareOnboardingGuide",
	"ShowOnboardingRolePicker", "Skill", "SubagentHandback", "TaskCreate",
	"TaskGet", "TaskList", "TaskStop", "TaskUpdate", "TodoWrite", "ToolSearch",
	"WaitForMcpServers", "WebFetch", "WebSearch", "Workflow", "Write",
}

// byProvider maps a provider name to its host's built-in tools.
var byProvider = map[string][]string{
	// Claude Code's built-in tools, for the Agent SDK and for a person's own
	// Claude Code (ADR 0027).
	"claude-agent-sdk": claudeCode,
	"claude-code":      claudeCode,
	// gitagent's tools at the pinned commit (crates/tools/src). skill and
	// todo are always on, so naming them changes nothing.
	"gitagent": {
		"apply_patch", "exec", "image_read", "memory", "plan", "read_file", "skill",
		"str_replace", "subagent", "todo", "workflow", "write_file", "write_stdin",
	},
	// agent_toolset_20260401, the toolset every Managed Agents agent gets:
	// one per tool config type in the SDK.
	"managed-agents": {"bash", "edit", "glob", "grep", "read", "web_fetch", "web_search", "write"},
	// OpenBot's agents get the tools of the provider each one runs, such as
	// Claude Code or Codex, under OpenBot's access settings, which Solaria
	// doesn't set (ADR 0026). So there are none to name.
	"openbot": {},
	// The stub is a fake host for tests and examples, so its tools are made
	// up.
	"stub": {"edit", "glob", "grep", "read", "shell", "web_fetch", "web_search", "write"},
}

// For returns the built-in tools of the named provider's host, sorted,
// and whether there is a list for it.
func For(provider string) ([]string, bool) {
	tools, ok := byProvider[provider]
	return slices.Sorted(slices.Values(tools)), ok
}

// Providers lists the providers with a tool list, sorted.
func Providers() []string {
	return slices.Sorted(func(yield func(string) bool) {
		for p := range byProvider {
			if !yield(p) {
				return
			}
		}
	})
}
