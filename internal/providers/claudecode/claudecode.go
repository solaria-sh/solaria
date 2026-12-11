// Package claudecode applies agents to a person's own Claude Code (ADR
// 0027). Apply writes each agent as a subagent file, agents/<name>.md, and
// its skills as skill folders, skills/<skill>/, in one of two places:
//
//   - user: ~/.claude, or $CLAUDE_CONFIG_DIR when that's set, for every
//     project on the machine;
//   - project: the .claude folder of the Target's
//     providers.claude-code.dir, which defaults to the Solaria project.
//
// Solaria never starts a session (ADR 0002). Apply records the command that
// does, claude --agent <name>, and the variables the agent's MCP servers
// read, which the person exports before starting claude. It writes nothing
// else: no plugin, no settings and no ~/.claude.json.
//
// The files are local, so Read hashes them and a hand edit shows as drift.
// Apply touches only what state says it wrote: plan fails on a file or
// skill folder that's in the way. On project, each file goes in the
// repository's local exclude file, so nobody commits it.
package claudecode

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
	"github.com/solaria-sh/solaria/internal/version"
)

// Name of the provider.
const Name = "claude-code"

// Placements.
const (
	// PlacementUser writes to ~/.claude, or $CLAUDE_CONFIG_DIR.
	PlacementUser = "user"
	// PlacementProject writes to the .claude folder of a project.
	PlacementProject = "project"
)

// Settings.
const (
	// settingDir is the Target's folder for project.
	settingDir = "dir"
	// settingClaudeMd is the Agent's switch for loading CLAUDE.md files.
	settingClaudeMd = "claudeMd"
)

// Binding outputs.
const (
	outRun = "run"
	// outRoot is the Claude Code folder the files are in, absolute.
	outRoot = "root"
	// outOwns lists what the agent owns under root, comma separated: its
	// agent file first, then skill folders with a trailing slash.
	outOwns = "owns"
	// outExport lists the variables to export before starting claude.
	outExport = "export"
	// outGitExclude is the exclude file apply added the files to, and
	// outGitPrefix the project folder's path from the repository's top.
	outGitExclude = "gitExclude"
	outGitPrefix  = "gitPrefix"
)

// New returns the provider for this machine's Claude Code.
func New(opts provider.Options) (provider.Provider, error) {
	home, _ := os.UserHomeDir()
	return NewWithEnv(opts, os.Getenv, home), nil
}

// NewWithEnv returns the provider with a given environment and home
// folder, for tests.
func NewWithEnv(opts provider.Options, getenv func(string) string, home string) *Provider {
	workDir := opts.WorkDir
	if abs, err := filepath.Abs(workDir); err == nil {
		workDir = abs
	}
	return &Provider{
		workDir: workDir, getenv: getenv, home: home,
		owned: map[string]bool{}, skills: map[string]skillUse{},
	}
}

// Provider is the claude-code provider. One instance lives for one plan
// and its apply.
type Provider struct {
	workDir string
	getenv  func(string) string
	home    string
	// owned holds the absolute paths state entries own, learned as refresh
	// reads them, so a skill folder another agent wrote isn't a clash.
	owned map[string]bool
	// skills holds the skill folders this run's agents write, by absolute
	// path, so two agents can share one only when it's the same skill, and
	// destroy keeps one another agent still uses.
	skills map[string]skillUse
	// targetChecked is set once Validate has checked the Target.
	targetChecked bool
}

type skillUse struct {
	agent  string
	digest resolve.Skill
}

// Name returns claude-code.
func (p *Provider) Name() string { return Name }

// Version is the Solaria version: the provider ships with it.
func (p *Provider) Version() string { return version.Version }

// Placements returns user and project.
func (p *Provider) Placements() []string { return []string{PlacementProject, PlacementUser} }

// Capabilities of a subagent file. Claude Code runs Anthropic models and
// connects over every MCP transport. It stops at maxTurns. A person is at
// the keyboard and approves tools under their own permission settings, so
// permissions.ask isn't denied; Validate warns that it isn't applied
// either. The session runs where the person starts it, so there's no
// sandbox, workspace or output schema to set.
func (p *Provider) Capabilities(string) provider.Capabilities {
	return provider.Capabilities{
		ModelProviders: []string{"anthropic"},
		MCPTransports:  []string{provider.TransportStdio, provider.TransportStreamableHTTP, provider.TransportSSE},
		Approvals:      true,
		Limits:         map[string]provider.Enforcement{"maxTurns": provider.EnforcedNative},
		Destroy:        provider.DestroyDelete,
	}
}

// Validate reports what a subagent file can't hold, and settings the
// provider doesn't know.
func (p *Provider) Validate(_ context.Context, a *resolve.Agent) []diag.Diagnostic {
	var diags []diag.Diagnostic
	where := fmt.Sprintf("%s on %s/%s", a.ID(), Name, a.Placement)
	errorf := func(format string, args ...any) {
		diags = append(diags, diag.Errorf("", diag.Pos{}, "%s: %s", where, fmt.Sprintf(format, args...)))
	}
	warnf := func(format string, args ...any) {
		diags = append(diags, diag.Warnf("", diag.Pos{}, "%s: %s", where, fmt.Sprintf(format, args...)))
	}
	d := a.Definition
	if !p.targetChecked {
		p.targetChecked = true
		diags = append(diags, p.validateTarget(a)...)
	}

	for _, k := range slices.Sorted(maps.Keys(d.Providers[Name])) {
		switch k {
		case settingClaudeMd:
			if _, ok := d.Providers[Name][k].(bool); !ok {
				errorf("spec.providers.%s.claudeMd must be true or false", Name)
			}
		default:
			errorf("spec.providers.%s.%s isn't a setting of this provider; it has claudeMd", Name, k)
		}
	}

	if d.Description == "" {
		errorf("spec.description is empty, and Claude Code skips an agent file without one")
	}
	if a.Sandbox != nil {
		errorf("the Target gives it Environment %q, and a Claude Code session runs where the person starts it, under their own sandbox settings; remove the Environment from this target", a.Environment)
	}
	for _, vn := range slices.Sorted(maps.Keys(d.Vaults)) {
		for _, c := range d.Vaults[vn].Credentials {
			if c.Env != "" {
				errorf("Vault %q sets the variable %s, and a Claude Code agent has no variables of its own; put the secret on the MCP server that needs it", vn, c.Env)
			}
		}
	}
	if asked := slices.Concat(d.Permissions.Ask.Builtin[Name], d.Permissions.Ask.MCP); len(asked) > 0 {
		warnf("permissions.ask isn't applied: Claude Code asks for %s as your own permission settings say", strings.Join(asked, ", "))
	}
	for _, name := range slices.Sorted(maps.Keys(d.Tools.MCP)) {
		s := d.Tools.MCP[name].Spec
		rem := resolve.PreferredRemote(s)
		if rem == nil && len(s.Packages) > 0 {
			if t := s.Packages[0].RegistryType; t != v1alpha1.RegistryNPM && t != v1alpha1.RegistryPyPI {
				errorf("McpServer %q comes from %s, and Claude Code runs npm and pypi packages only", name, t)
			}
		}
		if rem != nil && rem.OAuth != nil && len(rem.OAuth.Scopes) > 0 {
			warnf("McpServer %q: oauth.scopes isn't passed; Claude Code asks for the scopes the server advertises", name)
		}
	}
	if builtin, _ := d.Tools.BuiltinFor(Name); len(builtin) == 0 && len(d.Tools.MCP) == 0 {
		warnf("Claude Code gives an agent with no tools list every tool, so its built-in tools are denied by name; tools of your own MCP servers and plugins still reach it")
	}

	// Skill folders share one namespace: two agents in the target can
	// write the same one only when it's the same skill.
	root, err := p.root(a)
	if err != nil {
		errorf("%v", err)
		return diags
	}
	for _, s := range slices.Sorted(maps.Keys(d.Skills)) {
		full := filepath.Join(root, "skills", s)
		use, ok := p.skills[full]
		switch {
		case !ok:
			p.skills[full] = skillUse{agent: a.Name, digest: d.Skills[s]}
		case use.agent != a.Name && !reflect.DeepEqual(use.digest, d.Skills[s]):
			errorf("skill %s differs from Agent/%s's skill of the same name, and both would be %s; rename one", s, use.agent, show(full, p.home))
		}
	}
	return diags
}

// validateTarget reports what's wrong with the Target itself, once per
// run rather than once per agent.
func (p *Provider) validateTarget(a *resolve.Agent) []diag.Diagnostic {
	var diags []diag.Diagnostic
	errorf := func(format string, args ...any) {
		diags = append(diags, diag.Errorf("", diag.Pos{}, "Target %s on %s/%s: %s", a.Target, Name, a.Placement, fmt.Sprintf(format, args...)))
	}
	spec := a.Env
	for _, k := range slices.Sorted(maps.Keys(spec.Providers[Name])) {
		v := spec.Providers[Name][k]
		switch {
		case k == settingDir && a.Placement != PlacementProject:
			errorf("spec.providers.%s.dir is for the project placement; user writes to ~/.claude", Name)
		case k == settingDir:
			if s, ok := v.(string); !ok || s == "" {
				errorf("spec.providers.%s.dir must be a folder", Name)
			}
		default:
			errorf("spec.providers.%s.%s isn't a setting of this provider; it has dir", Name, k)
		}
	}
	if s := spec.Secrets; s != nil && s.Source == v1alpha1.SecretsDotenv {
		errorf("spec.secrets reads a dotenv file, which Claude Code doesn't read; use source env and export the variables before starting claude")
	}
	if spec.Inputs != nil && spec.Inputs.Setup != nil {
		errorf("spec.inputs.setup sets variables for setup steps, and Claude Code runs none")
	}
	if a.Placement == PlacementProject {
		if dir, err := p.projectDir(a); err != nil {
			errorf("%v", err)
		} else if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			errorf("the project placement writes to %s/.claude, and %s isn't a folder; set spec.providers.%s.dir to one", show(dir, p.home), show(dir, p.home), Name)
		}
	}
	return diags
}

// root is the Claude Code folder an agent's files go in.
func (p *Provider) root(a *resolve.Agent) (string, error) {
	if a.Placement == PlacementUser {
		if dir := p.getenv("CLAUDE_CONFIG_DIR"); dir != "" {
			return filepath.Abs(dir)
		}
		if p.home == "" {
			return "", fmt.Errorf("can't find your home folder for ~/.claude; set CLAUDE_CONFIG_DIR")
		}
		return filepath.Join(p.home, ".claude"), nil
	}
	dir, err := p.projectDir(a)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ".claude"), nil
}

// projectDir is the folder whose .claude the project placement writes:
// the Target's providers.claude-code.dir, relative to the Target's file,
// or the Solaria project.
func (p *Provider) projectDir(a *resolve.Agent) (string, error) {
	dir, _ := a.Env.Providers[Name][settingDir].(string)
	if dir == "" {
		return p.workDir, nil
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(a.EnvDir, dir)
	}
	return filepath.Abs(dir)
}

// Plan uses the default plan, then checks that apply won't overwrite what
// Solaria didn't write. An agent whose files would be different, because
// they move or Solaria renders them differently, is updated.
func (p *Provider) Plan(_ context.Context, desired *resolve.Agent, prior *state.Entry) (*provider.Plan, error) {
	pl := provider.DefaultPlan(desired, prior)
	root, err := p.root(desired)
	if err != nil {
		return nil, err
	}
	r, err := render(desired)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	if prior != nil && prior.Provider == Name {
		for _, own := range owns(prior) {
			mine[filepath.Join(prior.Binding.Outputs[outRoot], filepath.FromSlash(own))] = true
		}
	}
	for _, own := range r.owns {
		full := filepath.Join(root, filepath.FromSlash(own))
		if exists(full) && !mine[full] && !p.owned[full] {
			what := "the agent"
			if strings.HasSuffix(own, "/") {
				what = "the skill"
			}
			return nil, fmt.Errorf("%s exists and Solaria didn't write it; move it away, or rename %s", show(full, p.home), what)
		}
	}
	if pl.Action == provider.NoOp && (prior.Binding.Outputs[outRoot] != root || prior.RemoteHash != hash(r.files)) {
		pl.Action = provider.Update
		pl.Reason = "its files in Claude Code change"
	}
	if pl.Action == provider.NoOp {
		return pl, nil
	}
	if prior == nil || prior.Provider != Name || prior.Binding.Outputs[outRoot] != root {
		where := "writes " + show(filepath.Join(root, filepath.FromSlash(agentFile(desired.Name))), p.home)
		if n := len(r.owns) - 1; n > 0 {
			where += fmt.Sprintf(" and %d skill %s in %s", n, plural("folder", n), show(filepath.Join(root, "skills"), p.home))
		}
		pl.Notes = append(pl.Notes, where)
	}
	if len(r.signIns) > 0 {
		pl.Notes = append(pl.Notes, fmt.Sprintf("sign in to MCP %s %s with /mcp in Claude Code", plural("server", len(r.signIns)), strings.Join(r.signIns, ", ")))
	}
	if desired.Placement == PlacementProject && len(desired.Definition.Tools.MCP) > 0 {
		pl.Notes = append(pl.Notes, "Claude Code starts its MCP servers once you trust "+show(filepath.Dir(root), p.home))
	}
	return pl, nil
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// Apply writes the agent's files, removes those it no longer owns, and on
// project keeps the repository's exclude file in step.
func (p *Provider) Apply(_ context.Context, pl *provider.Plan) (*provider.Applied, error) {
	a := pl.Desired
	root, err := p.root(a)
	if err != nil {
		return nil, err
	}
	r, err := render(a)
	if err != nil {
		return nil, err
	}
	if err := write(root, r); err != nil {
		return nil, fmt.Errorf("write %s: %w", root, err)
	}

	var stale []string
	var prior *state.Entry
	if pl.Prior != nil && pl.Prior.Provider == Name {
		prior = pl.Prior
		for _, own := range owns(prior) {
			if prior.Binding.Outputs[outRoot] == root && slices.Contains(r.owns, own) {
				continue
			}
			stale = append(stale, own)
		}
		if err := p.removeOwned(prior, stale); err != nil {
			return nil, err
		}
	}

	b := state.Binding{
		HostID: show(filepath.Join(root, filepath.FromSlash(agentFile(a.Name))), p.home),
		Outputs: map[string]string{
			outRoot: root,
			outOwns: strings.Join(r.owns, ","),
		},
		Invocation: &state.Invocation{
			Argv:      []string{"claude", "--agent", a.Name},
			Workspace: state.WorkspaceCwd,
			Task:      state.TaskInput{Flag: "-p", Stdin: true},
			Env:       r.export,
		},
	}
	b.Outputs[outRun] = "claude --agent " + a.Name
	if a.Placement == PlacementProject {
		dir := filepath.Dir(root)
		b.Outputs[outRun] = "cd " + shellPath(dir, p.home) + " && " + b.Outputs[outRun]
		if file, prefix, ok := gitExclude(dir); ok {
			if err := editExclude(file, excludeLines(prefix, r.owns), nil); err != nil {
				return nil, err
			}
			b.Outputs[outGitExclude], b.Outputs[outGitPrefix] = file, prefix
		}
	}
	if len(r.export) > 0 {
		b.Outputs[outExport] = strings.Join(r.export, ", ")
	}
	return &provider.Applied{Binding: b, RemoteHash: hash(r.files)}, nil
}

// Read hashes the agent's files as they are now. A missing agent file
// means the agent is gone.
func (p *Provider) Read(_ context.Context, e *state.Entry) (*provider.Observed, error) {
	root := e.Binding.Outputs[outRoot]
	o := owns(e)
	if root == "" || len(o) == 0 {
		return &provider.Observed{Exists: false}, nil
	}
	for _, own := range o {
		p.owned[filepath.Join(root, filepath.FromSlash(own))] = true
	}
	files, ok, err := readOwned(root, o)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	if !ok {
		return &provider.Observed{Exists: false}, nil
	}
	return &provider.Observed{Exists: true, RemoteHash: hash(files)}, nil
}

// Destroy deletes the agent's files, except a skill folder another agent
// in this run still writes, and their exclude entries.
func (p *Provider) Destroy(_ context.Context, e *state.Entry) error {
	return p.removeOwned(e, owns(e))
}

// removeOwned deletes some of what an entry owns, keeping skill folders
// another agent of this run writes, and drops their exclude entries.
func (p *Provider) removeOwned(e *state.Entry, which []string) error {
	root := e.Binding.Outputs[outRoot]
	if root == "" {
		return nil
	}
	agent := strings.TrimPrefix(e.ID, v1alpha1.KindAgent+"/")
	var gone []string
	for _, own := range which {
		if use, ok := p.skills[filepath.Join(root, filepath.FromSlash(strings.TrimSuffix(own, "/")))]; ok && use.agent != agent {
			continue
		}
		gone = append(gone, own)
	}
	if err := remove(root, gone); err != nil {
		return fmt.Errorf("remove from %s: %w", root, err)
	}
	if file := e.Binding.Outputs[outGitExclude]; file != "" {
		if err := editExclude(file, nil, excludeLines(e.Binding.Outputs[outGitPrefix], gone)); err != nil {
			return err
		}
	}
	return nil
}

// owns lists what an entry owns under its root.
func owns(e *state.Entry) []string {
	s := e.Binding.Outputs[outOwns]
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// show writes a path for people: from ~ when it's under the home folder.
func show(p, home string) string {
	if home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(filepath.Join("~", rel))
		}
	}
	return p
}

// shellPath writes a folder for a shell command: from ~ when it's under
// the home folder and needs no quotes, otherwise quoted when it must be.
func shellPath(p, home string) string {
	if s := show(p, home); s != p && plainWord(s) {
		return s
	}
	if plainWord(p) {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

func plainWord(s string) bool {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_./~+-@%:,", r)
	}
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0
}
