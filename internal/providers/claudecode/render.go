package claudecode

import (
	"bytes"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/digest"
	"github.com/solaria-sh/solaria/internal/providers/tools"
	"github.com/solaria-sh/solaria/internal/resolve"
)

// rendered is what apply writes for one agent: files by their path under
// the Claude Code folder, with forward slashes.
type rendered struct {
	files map[string][]byte
	// owns lists what the agent owns under the folder: its agent file and
	// each skill folder, with a trailing slash. Destroy deletes these.
	owns []string
	// export lists the variables the agent's MCP servers read, to export
	// before starting claude.
	export []string
	// signIns lists the MCP servers that sign in with MCP OAuth.
	signIns []string
}

// frontmatter is a subagent file's YAML header, in the order Claude Code's
// docs list the fields.
type frontmatter struct {
	Name            string                 `yaml:"name"`
	Description     string                 `yaml:"description"`
	Model           string                 `yaml:"model,omitempty"`
	Effort          string                 `yaml:"effort,omitempty"`
	MaxTurns        int                    `yaml:"maxTurns,omitempty"`
	Tools           []string               `yaml:"tools,omitempty,flow"`
	DisallowedTools []string               `yaml:"disallowedTools,omitempty,flow"`
	Skills          []string               `yaml:"skills,omitempty,flow"`
	OmitClaudeMd    bool                   `yaml:"omitClaudeMd,omitempty"`
	MCPServers      []map[string]mcpServer `yaml:"mcpServers,omitempty"`
}

// mcpServer is an entry in .mcp.json's schema, which mcpServers takes
// inline.
type mcpServer struct {
	Type    string            `yaml:"type"`
	URL     string            `yaml:"url,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
	Command string            `yaml:"command,omitempty"`
	Args    []string          `yaml:"args,omitempty,flow"`
	Env     map[string]string `yaml:"env,omitempty"`
	OAuth   *oauth            `yaml:"oauth,omitempty"`
}

type oauth struct {
	ClientID string `yaml:"clientId,omitempty"`
}

// agentFile is the agent's file under the Claude Code folder.
func agentFile(name string) string { return "agents/" + name + ".md" }

// skillDir is a skill's folder under the Claude Code folder, with the
// trailing slash that marks a folder in owns.
func skillDir(name string) string { return "skills/" + name + "/" }

// render maps the definition to an agent file and skill folders.
func render(a *resolve.Agent) (*rendered, error) {
	d := a.Definition
	r := &rendered{files: map[string][]byte{}}
	fm := frontmatter{
		Name:         a.Name,
		Description:  d.Description,
		Model:        anthropicModel(d.Model.Preferred),
		Effort:       string(d.Model.Effort),
		MaxTurns:     d.Limits.MaxTurns,
		OmitClaudeMd: !claudeMd(d),
	}

	builtin, _ := d.Tools.BuiltinFor(Name)
	fm.Tools = slices.Clone(builtin)
	exports := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(d.Tools.MCP)) {
		ref := d.Tools.MCP[name]
		if ref.AllowTools == nil {
			fm.Tools = append(fm.Tools, mcpTool(name, "*"))
		} else {
			for _, t := range ref.AllowTools {
				fm.Tools = append(fm.Tools, mcpTool(name, t))
			}
		}
		s, oauthed := server(ref.Spec, exports)
		fm.MCPServers = append(fm.MCPServers, map[string]mcpServer{name: s})
		if oauthed {
			r.signIns = append(r.signIns, name)
		}
	}
	if len(fm.Tools) == 0 {
		// Claude Code reads a missing or empty tools list as every tool, so
		// an agent without tools has the built-in ones denied by name.
		fm.DisallowedTools, _ = tools.For(Name)
	}
	r.export = slices.Sorted(maps.Keys(exports))

	for _, s := range slices.Sorted(maps.Keys(d.Skills)) {
		fm.Skills = append(fm.Skills, s)
		r.owns = append(r.owns, skillDir(s))
		dir := a.SkillDirs[s]
		for _, rel := range slices.Sorted(maps.Keys(d.Skills[s].Files)) {
			content, err := resolve.ReadText(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil {
				return nil, fmt.Errorf("read skill %s: %w", s, err)
			}
			r.files[path.Join("skills", s, rel)] = content
		}
	}

	var buf bytes.Buffer
	buf.WriteString("---\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(fm); err != nil {
		return nil, fmt.Errorf("render %s: %w", agentFile(a.Name), err)
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	buf.WriteString("---\n")
	buf.WriteString(instructions(d))
	r.files[agentFile(a.Name)] = buf.Bytes()
	r.owns = append([]string{agentFile(a.Name)}, r.owns...)
	return r, nil
}

// hash is the remote hash of a set of files: what Read compares.
func hash(files map[string][]byte) string {
	sums := make(map[string]string, len(files))
	for p, c := range files {
		sums[p] = digest.Bytes(c)
	}
	h, err := digest.Of(sums)
	if err != nil {
		panic(err) // a map of strings always encodes
	}
	return h
}

// server maps an McpServer to Claude Code's form: a streamable HTTP
// remote, else an SSE one, else the first package over stdio. A secret is
// written as ${NAME}, which Claude Code expands from the environment claude
// starts with, and NAME is added to exports. A remote that declares MCP
// OAuth gets no Authorization header: Claude Code signs in itself.
func server(s v1alpha1.McpServerSpec, exports map[string]bool) (mcpServer, bool) {
	if rem := resolve.PreferredRemote(s); rem != nil {
		m := mcpServer{Type: "http", URL: rem.URL, Headers: values(rem.Headers, exports)}
		if rem.Type == v1alpha1.RemoteSSE {
			m.Type = "sse"
		}
		if rem.OAuth != nil && rem.OAuth.ClientID != "" {
			m.OAuth = &oauth{ClientID: rem.OAuth.ClientID}
		}
		return m, rem.OAuth != nil
	}
	// Claude Code doesn't expand ${NAME} in an agent file's env, but a stdio
	// server inherits the environment claude starts with. So a variable
	// named after its secret is left out, and one under another name is
	// set by a shell from the secret's variable.
	pkg := s.Packages[0]
	m := mcpServer{Type: "stdio"}
	m.Command, m.Args = command(pkg)
	var renames []string
	for _, kv := range pkg.EnvironmentVariables {
		switch {
		case kv.SecretRef == "":
			if m.Env == nil {
				m.Env = map[string]string{}
			}
			m.Env[kv.Name] = kv.Value
		case kv.Name == kv.SecretRef:
			exports[kv.SecretRef] = true
		default:
			exports[kv.SecretRef] = true
			renames = append(renames, `"`+shellEscape(kv.Name)+`=$`+kv.SecretRef+`"`)
		}
	}
	if len(renames) > 0 {
		m.Args = append([]string{"-c", "exec env " + strings.Join(renames, " ") + ` "$0" "$@"`, m.Command}, m.Args...)
		m.Command = "sh"
	}
	return m, false
}

// shellEscape escapes text for a double-quoted shell word.
func shellEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`").Replace(s)
}

// command runs a package the way Claude Code's docs do: npx or uvx.
func command(pkg v1alpha1.MCPPackage) (string, []string) {
	var cmd string
	var args []string
	switch pkg.RegistryType {
	case v1alpha1.RegistryPyPI:
		cmd, args = "uvx", []string{pkg.Identifier + "==" + pkg.Version}
	default:
		cmd, args = "npx", []string{"-y", pkg.Identifier + "@" + pkg.Version}
	}
	for _, a := range pkg.PackageArguments {
		if a.Type == v1alpha1.ArgumentNamed {
			args = append(args, a.Name)
		}
		args = append(args, a.Value)
	}
	return cmd, args
}

func values(kvs []v1alpha1.KeyValue, exports map[string]bool) map[string]string {
	if len(kvs) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, kv := range kvs {
		if kv.SecretRef != "" {
			out[kv.Name] = "${" + kv.SecretRef + "}"
			exports[kv.SecretRef] = true
		} else {
			out[kv.Name] = kv.Value
		}
	}
	return out
}

// anthropicModel drops the model provider: Claude Code takes Anthropic
// model names only, and plan has checked the provider.
func anthropicModel(ref string) string {
	_, model, ok := strings.Cut(ref, ":")
	if !ok {
		return ref
	}
	return model
}

// mcpTool is an MCP tool's name inside Claude Code.
func mcpTool(server, tool string) string { return "mcp__" + server + "__" + tool }

// instructions joins an agent's instruction files into the body.
func instructions(d resolve.Definition) string {
	if len(d.Instructions) == 0 {
		return ""
	}
	parts := make([]string, len(d.Instructions))
	for i, s := range d.Instructions {
		parts[i] = strings.TrimRight(s, "\n")
	}
	return strings.Join(parts, "\n\n") + "\n"
}

// claudeMd reports whether the agent loads the person's CLAUDE.md files.
func claudeMd(d resolve.Definition) bool {
	v, _ := d.Providers[Name][settingClaudeMd].(bool)
	return v
}
