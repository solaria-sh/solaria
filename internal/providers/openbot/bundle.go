package openbot

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/resolve"
)

// bundle is what one apply hands over, collected step by step and written
// by Finish.
type bundle struct {
	// agents are the agents applied, by name, with what changes for each.
	agents map[string]*agentItem
	// routines are the routines applied or deleted, in apply order.
	routines []*routineItem
	// removed are the agents to delete.
	removed []string
}

type agentItem struct {
	a *resolve.Agent
	w *work
}

func newBundle() *bundle { return &bundle{agents: map[string]*agentItem{}} }

func (b *bundle) addAgent(a *resolve.Agent, w *work) {
	b.agents[a.Name] = &agentItem{a: a, w: w}
}

// created lists the agents the import file carries, sorted.
func (b *bundle) created() []*agentItem {
	var out []*agentItem
	for _, n := range slices.Sorted(maps.Keys(b.agents)) {
		if b.agents[n].w.create {
			out = append(out, b.agents[n])
		}
	}
	return out
}

// files is a bundle being written: paths inside the bundle, with forward
// slashes, to contents.
type files map[string][]byte

// Finish writes the bundle and returns its steps. With nothing to hand
// over it writes nothing.
func (p *Provider) Finish(context.Context) (*provider.Handoff, error) {
	f := files{}
	steps, err := p.steps(f)
	if err != nil {
		return nil, fmt.Errorf("openbot: %w", err)
	}
	if len(steps) == 0 {
		return nil, nil
	}
	var md strings.Builder
	fmt.Fprintf(&md, "# Finish in OpenBot\n\nSolaria wrote these steps when it applied target %s (state serial %s). Do them in order. Paths start at the project folder.\n\n", p.target, filepath.Base(p.dir))
	for i, s := range steps {
		fmt.Fprintf(&md, "%d. %s\n", i+1, s)
	}
	f["STEPS.md"] = []byte(md.String())

	dir := filepath.Join(p.workDir, p.dir)
	if err := os.RemoveAll(dir); err != nil {
		return nil, fmt.Errorf("openbot: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(f)) {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, fmt.Errorf("openbot: %w", err)
		}
		if err := os.WriteFile(full, f[name], 0o644); err != nil {
			return nil, fmt.Errorf("openbot: %w", err)
		}
	}
	return &provider.Handoff{Title: "Finish in OpenBot", File: p.stepsFile(), Steps: steps}, nil
}

// rel is a file of the bundle as the steps name it: from the project
// folder.
func (p *Provider) rel(name string) string {
	return filepath.ToSlash(filepath.Join(p.dir, filepath.FromSlash(name)))
}

// steps renders every step in order, adding the files they point at:
// the import, then each agent with its routines, then MCP servers, then
// what to delete.
func (p *Provider) steps(f files) ([]string, error) {
	var out []string
	created := p.b.created()
	inImport := map[string]bool{}
	for _, it := range created {
		inImport[it.a.Name] = true
	}
	removed := map[string]bool{}
	for _, n := range p.b.removed {
		removed[n] = true
	}

	// Routines go in the import when their agent does; the rest are steps
	// under their agent.
	importRoutines := map[string][]map[string]any{}
	routineSteps := map[string][]string{}
	for _, r := range p.b.routines {
		for _, op := range r.ops() {
			switch {
			case op.add && inImport[op.agent]:
				importRoutines[op.agent] = append(importRoutines[op.agent], manifestRoutine(r.desired))
				routineSteps[op.agent] = append(routineSteps[op.agent], r.optionSteps(op.agent, nil)...)
			case op.add || op.edit:
				routineSteps[op.agent] = append(routineSteps[op.agent], p.routineStep(f, r, op)...)
			case op.remove && !removed[op.agent]:
				routineSteps[op.agent] = append(routineSteps[op.agent], fmt.Sprintf("%s: delete the routine %s.", op.agent, r.name))
			}
		}
	}

	if len(created) > 0 {
		zipped, err := p.importFile(created, importRoutines)
		if err != nil {
			return nil, err
		}
		f["import.zip"] = zipped
		names := make([]string, len(created))
		for i, it := range created {
			names[i] = it.a.Name
		}
		out = append(out, fmt.Sprintf("Import %s: in OpenBot, click the server name at the top of the sidebar, then Server settings, Import, Grok Bot, Choose export file. (That choice reads any file in OpenBot's import format.) It adds %s. If OpenBot asks about duplicate agents, one with the same name is there already: cancel, rename or delete it, and import again.",
			p.rel("import.zip"), list(names)))
	}

	servers := map[string]*serverItem{}
	for _, n := range slices.Sorted(maps.Keys(p.b.agents)) {
		it := p.b.agents[n]
		s, err := p.agentSteps(f, it)
		if err != nil {
			return nil, err
		}
		out = append(out, s...)
		out = append(out, routineSteps[n]...)
		delete(routineSteps, n)
		it.collectServers(servers)
	}
	// Routines of agents this apply didn't touch.
	for _, n := range slices.Sorted(maps.Keys(routineSteps)) {
		out = append(out, routineSteps[n]...)
	}
	for _, n := range slices.Sorted(maps.Keys(servers)) {
		out = append(out, servers[n].steps()...)
	}
	for _, n := range slices.Sorted(slices.Values(p.b.removed)) {
		out = append(out, fmt.Sprintf("Delete the agent %s in OpenBot. Its routines go with it.", n))
	}
	return out, nil
}

// agentSteps lists what the person does for one agent, other than its
// MCP servers and routines.
func (p *Provider) agentSteps(f files, it *agentItem) ([]string, error) {
	a, w := it.a, it.w
	var out []string
	if w.instructions {
		name := a.Name + "/AGENTS.md"
		text := instructions(a.Definition)
		if text == "" {
			out = append(out, fmt.Sprintf("%s: in its settings, Instructions, delete the instructions: the agent has none now.", a.Name))
		} else {
			f[name] = []byte(text)
			out = append(out, fmt.Sprintf("%s: in its settings, Instructions, replace everything with the contents of %s.", a.Name, p.rel(name)))
		}
	}
	if w.model != "" {
		out = append(out, fmt.Sprintf("%s: in its settings, Provider settings, choose %s.", a.Name, modelText(w.model, w.effort)))
	}
	if w.description != nil {
		out = append(out, fmt.Sprintf("%s: change its description to: %s", a.Name, orNone(*w.description)))
	}
	if w.title != nil {
		out = append(out, fmt.Sprintf("%s: change its title to: %s", a.Name, orNone(*w.title)))
	}
	for _, s := range w.skills {
		folder := a.Name + "/skills/" + s
		if err := copySkill(f, a, s, folder); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprintf("%s: in its Skills, replace or add the skill %s with the folder %s.", a.Name, s, p.rel(folder)))
	}
	for _, s := range w.skillsRemoved {
		out = append(out, fmt.Sprintf("%s: in its Skills, remove the skill %s.", a.Name, s))
	}
	return out, nil
}

// modelText names a model as provider:model reads in OpenBot.
func modelText(model, effort string) string {
	mp, m, ok := strings.Cut(model, ":")
	s := "the model " + model
	if ok {
		s = fmt.Sprintf("the model %s from %s", m, mp)
	}
	if effort != "" {
		s += ", with reasoning effort " + effort
	}
	return s
}

func orNone(s string) string {
	if s == "" {
		return "(nothing)"
	}
	return s
}

func copySkill(f files, a *resolve.Agent, skill, to string) error {
	dir := a.SkillDirs[skill]
	for _, rel := range slices.Sorted(maps.Keys(a.Definition.Skills[skill].Files)) {
		content, err := resolve.ReadText(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("read skill %s: %w", skill, err)
		}
		f[path.Join(to, rel)] = content
	}
	return nil
}

// importFile builds OpenBot's agent import file: openbot-import.json and,
// for each agent, its skill folders under agents/<name>/. The instructions
// aren't in it: files in an import land in the agent's imported/ folder,
// which isn't where OpenBot reads instructions (ADR 0026).
func (p *Provider) importFile(created []*agentItem, routines map[string][]map[string]any) ([]byte, error) {
	inner := files{}
	agents := make([]map[string]any, 0, len(created))
	for _, it := range created {
		a := it.a
		skills := []string{}
		for _, s := range slices.Sorted(maps.Keys(a.Definition.Skills)) {
			folder := "agents/" + a.Name + "/skills/" + s
			if err := copySkill(inner, a, s, folder); err != nil {
				return nil, err
			}
			skills = append(skills, folder)
		}
		agent := map[string]any{
			"key":         a.Name,
			"name":        a.Name,
			"description": a.Definition.Description,
			"skills":      skills,
			"routines":    orEmpty(routines[a.Name]),
			"memories":    []string{},
		}
		if t := title(a.Definition); t != "" {
			agent["title"] = t
		}
		agents = append(agents, agent)
	}
	manifest := map[string]any{
		"format":   "openbot-agent-import",
		"version":  1,
		"source":   map[string]any{"app": "solaria"},
		"agents":   agents,
		"channels": []any{},
	}
	var mb bytes.Buffer
	enc := json.NewEncoder(&mb)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(manifest); err != nil {
		return nil, err
	}
	inner["openbot-import.json"] = mb.Bytes()

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	// A fixed time, so the same agents make the same file.
	stamp := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, name := range slices.Sorted(maps.Keys(inner)) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: stamp})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(inner[name]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func orEmpty(v []map[string]any) []map[string]any {
	if v == nil {
		return []map[string]any{}
	}
	return v
}

// serverItem is one MCP server and the agents whose use of it changes.
type serverItem struct {
	name          string
	spec          v1alpha1.McpServerSpec
	grant, revoke []string
	edit          bool
	// secret is a vault credential's secret for the server, and oauth
	// says a credential signs in with MCP OAuth.
	secret string
	oauth  bool
}

func (it *agentItem) collectServers(servers map[string]*serverItem) {
	d := it.a.Definition
	get := func(name string) *serverItem {
		s := servers[name]
		if s == nil {
			s = &serverItem{name: name}
			servers[name] = s
		}
		if m, ok := d.Tools.MCP[name]; ok {
			s.spec = m.Spec
			for _, vn := range sortedKeys(d.Vaults) {
				for _, c := range d.Vaults[vn].Credentials {
					if c.MCPServer == name {
						s.secret, s.oauth = c.SecretRef, s.oauth || c.OAuth
					}
				}
			}
		}
		return s
	}
	for _, n := range it.w.grant {
		s := get(n)
		s.grant = append(s.grant, it.a.Name)
	}
	for _, n := range it.w.edit {
		get(n).edit = true
	}
	for _, n := range it.w.revoke {
		s := get(n)
		s.revoke = append(s.revoke, it.a.Name)
	}
}

func (s *serverItem) steps() []string {
	var out []string
	where := "Settings, Connectors and MCP servers, Connect to a custom MCP"
	if len(s.grant) > 0 {
		out = append(out, fmt.Sprintf("MCP server %s: if it isn't in OpenBot yet, add it in %s: %s Then let %s use it.",
			s.name, where, s.details(), list(s.grant)))
	} else if s.edit {
		out = append(out, fmt.Sprintf("MCP server %s: in Settings, Connectors and MCP servers, edit it to: %s", s.name, s.details()))
	}
	if len(s.revoke) > 0 {
		out = append(out, fmt.Sprintf("MCP server %s: stop %s using it. Remove the server if no agent uses it any more.", s.name, list(s.revoke)))
	}
	return out
}

// details describes a server the way OpenBot's form asks for it. Secrets
// are named, never written.
func (s *serverItem) details() string {
	var parts []string
	signIn := s.oauth
	if r := remote(s.spec); r != nil {
		parts = append(parts, "name "+s.name, "transport HTTP", "address "+r.URL)
		for _, h := range r.Headers {
			parts = append(parts, fmt.Sprintf("header %s: %s", h.Name, value(h)))
		}
		if s.secret != "" {
			parts = append(parts, "header Authorization: Bearer, a space, then the secret "+s.secret)
		}
		signIn = signIn || r.OAuth != nil
	} else if len(s.spec.Packages) > 0 {
		pkg := s.spec.Packages[0]
		cmd, args := command(pkg)
		parts = append(parts, "name "+s.name, "transport stdio", "command "+cmd, "arguments "+strings.Join(args, " "))
		for _, v := range pkg.EnvironmentVariables {
			parts = append(parts, fmt.Sprintf("environment variable %s: %s", v.Name, value(v)))
		}
	}
	text := strings.Join(parts, "; ") + "."
	if signIn {
		text += " Sign in to it when OpenBot asks."
	}
	return text
}

// remote is the server's first streamable HTTP remote, which OpenBot can
// reach; capabilities make sure there's a package otherwise.
func remote(s v1alpha1.McpServerSpec) *v1alpha1.MCPRemote {
	for i := range s.Remotes {
		if s.Remotes[i].Type == v1alpha1.RemoteStreamableHTTP {
			return &s.Remotes[i]
		}
	}
	return nil
}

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

func value(kv v1alpha1.KeyValue) string {
	if kv.SecretRef != "" {
		return "the secret " + kv.SecretRef
	}
	return kv.Value
}
