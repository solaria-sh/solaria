package config

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/diag"
)

// oldTools are the host-neutral built-in tool names ADR 0023 removed, and
// what each provider's mapping turned them into. Migration errors use them
// to say what to write instead.
var oldTools = map[string]map[string][]string{
	"shell":      {"claude-agent-sdk": {"Bash"}, "managed-agents": {"bash"}, "gitagent": {"exec", "write_stdin"}},
	"read":       {"claude-agent-sdk": {"Read"}, "managed-agents": {"read"}, "gitagent": {"read_file", "image_read"}},
	"write":      {"claude-agent-sdk": {"Write"}, "managed-agents": {"write"}, "gitagent": {"write_file"}},
	"edit":       {"claude-agent-sdk": {"Edit"}, "managed-agents": {"edit"}, "gitagent": {"str_replace", "apply_patch"}},
	"glob":       {"claude-agent-sdk": {"Glob"}, "managed-agents": {"glob"}},
	"grep":       {"claude-agent-sdk": {"Grep"}, "managed-agents": {"grep"}},
	"web_fetch":  {"claude-agent-sdk": {"WebFetch"}, "managed-agents": {"web_fetch"}},
	"web_search": {"claude-agent-sdk": {"WebSearch"}, "managed-agents": {"web_search"}},
}

// oldToolProviders are the providers a migration error suggests names for.
var oldToolProviders = []string{"claude-agent-sdk", "managed-agents", "gitagent"}

// oldToolShapes reports the tool fields ADR 0023 reshaped when a document
// still uses a plain list for them.
func oldToolShapes(path string, root, kind *yaml.Node) *diag.Diagnostic {
	report := func(k *yaml.Node, format string, args ...any) *diag.Diagnostic {
		d := diag.Errorf(path, pos(k), format, args...)
		return &d
	}
	switch kind.Value {
	case v1alpha1.KindAgent:
		if k, v, ok := locate(root, []string{"spec", "tools", "builtin"}); ok && v.Kind == yaml.SequenceNode {
			return report(k, "spec.tools.builtin is now keyed by provider, in each host's own names (ADR 0023); "+
				"for %s write %s, keeping the providers this agent deploys to%s",
				flowList(scalars(v)), byProvider(scalars(v)), unmapped(scalars(v)))
		}
		if k, v, ok := locate(root, []string{"spec", "permissions", "ask"}); ok && v.Kind == yaml.SequenceNode {
			mcp, builtin := splitAsk(scalars(v))
			return report(k, "spec.permissions.ask is now split into mcp and builtin, and builtin is keyed by provider (ADR 0023); write %s",
				askShape(flowList(mcp), byProvider(builtin), len(mcp) > 0, len(builtin) > 0))
		}
	case v1alpha1.KindTarget:
		_, overrides, _ := locate(root, []string{"spec", "overrides"})
		if overrides.Kind != yaml.MappingNode {
			return nil
		}
		provider := ""
		if _, v, ok := locate(root, []string{"spec", "provider"}); ok && v.Kind == yaml.ScalarNode {
			provider = v.Value
		}
		for i := 0; i+1 < len(overrides.Content); i += 2 {
			name := overrides.Content[i].Value
			k, v, ok := locate(root, []string{"spec", "overrides", name, "permissions", "ask"})
			if !ok || v.Kind != yaml.SequenceNode {
				continue
			}
			mcp, builtin := splitAsk(scalars(v))
			var names []string
			for _, t := range builtin {
				names = append(names, oldTools[t][provider]...)
			}
			if len(names) == 0 {
				names = builtin
			}
			return report(k, "spec.overrides.%s.permissions.ask is now split into mcp and builtin, with built-in tools in this target's provider's names (ADR 0023); write %s",
				name, askShape(flowList(mcp), flowList(names), len(mcp) > 0, len(builtin) > 0))
		}
	}
	return nil
}

func scalars(seq *yaml.Node) []string {
	var out []string
	for _, n := range seq.Content {
		if n = resolve(n); n.Kind == yaml.ScalarNode {
			out = append(out, n.Value)
		}
	}
	return out
}

// splitAsk separates MCP tools (server/tool) from built-in ones.
func splitAsk(tools []string) (mcp, builtin []string) {
	for _, t := range tools {
		if strings.Contains(t, "/") {
			mcp = append(mcp, t)
		} else {
			builtin = append(builtin, t)
		}
	}
	return mcp, builtin
}

func flowList(items []string) string {
	return "[" + strings.Join(items, ", ") + "]"
}

// byProvider writes old tool names as each provider's own, in flow YAML.
func byProvider(tools []string) string {
	var parts []string
	for _, p := range oldToolProviders {
		var names []string
		for _, t := range tools {
			for _, n := range oldTools[t][p] {
				if !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		}
		parts = append(parts, p+": "+flowList(names))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// unmapped notes old names a provider had no tool for.
func unmapped(tools []string) string {
	var notes []string
	for _, p := range oldToolProviders {
		var missing []string
		for _, t := range tools {
			if _, known := oldTools[t]; known && len(oldTools[t][p]) == 0 {
				missing = append(missing, t)
			}
		}
		if len(missing) > 0 {
			notes = append(notes, fmt.Sprintf("%s has no tool for %s", p, strings.Join(missing, ", ")))
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return " (" + strings.Join(notes, "; ") + ")"
}

func askShape(mcp, builtin string, hasMCP, hasBuiltin bool) string {
	var parts []string
	if hasMCP {
		parts = append(parts, "mcp: "+mcp)
	}
	if hasBuiltin {
		parts = append(parts, "builtin: "+builtin)
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
