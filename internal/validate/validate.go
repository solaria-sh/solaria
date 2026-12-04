// Package validate checks a loaded set of resources for problems the schema
// can't see: references between resources, files on disk, and choices that
// cost portability.
//
// Provider capabilities (which models, transports and sandboxes a host
// accepts) are checked at plan time, once a target's provider is known.
package validate

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/providers/tools"
	"github.com/solaria-sh/solaria/internal/resolve"
)

// Validate checks every resource in the set.
func Validate(set *config.Set) diag.List {
	var diags diag.List
	for _, r := range set.Kind(v1alpha1.KindAgent) {
		diags = append(diags, agent(set, r)...)
	}
	for _, r := range set.Kind(v1alpha1.KindTarget) {
		diags = append(diags, target(set, r)...)
	}
	for _, r := range set.Kind(v1alpha1.KindEnvironment) {
		diags = append(diags, environment(set, r)...)
	}
	for _, r := range set.Kind(v1alpha1.KindVault) {
		diags = append(diags, vault(set, r)...)
	}
	for _, r := range set.Kind(v1alpha1.KindMcpServer) {
		diags = append(diags, mcpServer(r)...)
	}
	for _, r := range set.Kind(v1alpha1.KindRoutine) {
		diags = append(diags, routine(set, r)...)
	}
	diags = append(diags, routineTargets(set)...)
	return diags
}

// vault checks that each credential is named once and unlocks something
// that exists and uses it.
func vault(set *config.Set, r *config.Resource) diag.List {
	var diags diag.List
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	names := map[string]int{}
	for i, c := range r.Vault().Spec.Credentials {
		at := func(path ...string) diag.Pos {
			return r.Pos(append([]string{"spec", "credentials", strconv.Itoa(i)}, path...)...)
		}
		if prev, dup := names[c.Name]; dup {
			errorf(at("name"), "spec.credentials[%d].name: %q is also spec.credentials[%d]", i, c.Name, prev)
		} else {
			names[c.Name] = i
		}
		m := c.For.MCPServer
		if m == nil {
			if c.OAuth != nil {
				errorf(at("oauth"), "spec.credentials[%d].oauth: a sign-in unlocks an MCP server; set for.mcpServer, or use secretRef for a variable", i)
			}
			continue
		}
		srv := set.Lookup(v1alpha1.KindMcpServer, m.Ref)
		switch {
		case !set.Exists(v1alpha1.KindMcpServer, m.Ref):
			errorf(at("for", "mcpServer", "ref"), "spec.credentials[%d].for.mcpServer.ref: no McpServer named %q", i, m.Ref)
		case srv == nil:
			// The server exists but failed to load; its own errors say why.
		case c.OAuth != nil:
			if !signsIn(srv.McpServer().Spec) {
				errorf(at("oauth"), "spec.credentials[%d].oauth: McpServer %q doesn't sign in with MCP OAuth; set oauth on the remote it connects to, or use secretRef", i, m.Ref)
			}
		case !slices.Contains(resolve.ServerSecrets(srv.McpServer().Spec), c.SecretRef):
			errorf(at("secretRef"), "spec.credentials[%d].secretRef: McpServer %q doesn't use secret %q in a header or a package variable", i, m.Ref, c.SecretRef)
		}
	}
	return diags
}

func agent(set *config.Set, r *config.Resource) diag.List {
	var diags diag.List
	spec := r.Agent().Spec
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}

	for i, path := range spec.Instructions {
		p := r.Pos("spec", "instructions", strconv.Itoa(i))
		if err := regularFile(r.Dir(), path); err != nil {
			errorf(p, "spec.instructions[%d]: %v", i, err)
		}
	}

	skillNames := map[string]int{}
	for i, path := range spec.Skills {
		p := r.Pos("spec", "skills", strconv.Itoa(i))
		name, err := skill(r.Dir(), path)
		if err != nil {
			errorf(p, "spec.skills[%d]: %v", i, err)
			continue
		}
		if prev, ok := skillNames[name]; ok {
			errorf(p, "spec.skills[%d]: skill %q is also spec.skills[%d]", i, name, prev)
			continue
		}
		skillNames[name] = i
	}

	diags = append(diags, outputSchema(r)...)

	mcp := map[string]*v1alpha1.MCPToolRef{}
	if t := spec.Tools; t != nil {
		diags = append(diags, builtinTools(r, t.Builtin)...)
		for i := range t.MCP {
			ref := &t.MCP[i]
			p := r.Pos("spec", "tools", "mcp", strconv.Itoa(i), "ref")
			if !set.Exists(v1alpha1.KindMcpServer, ref.Ref) {
				errorf(p, "spec.tools.mcp[%d].ref: no McpServer named %q", i, ref.Ref)
			}
			if _, dup := mcp[ref.Ref]; dup {
				errorf(p, "spec.tools.mcp[%d].ref: McpServer %q is referenced twice", i, ref.Ref)
				continue // keep the first reference's allowTools
			}
			mcp[ref.Ref] = ref
		}
	}

	diags = append(diags, vaultRefs(set, r, mcp)...)

	if perm := spec.Permissions; perm != nil && perm.Ask != nil {
		for i, tool := range perm.Ask.MCP {
			if msg := askMCP(tool, mcp); msg != "" {
				errorf(r.Pos("spec", "permissions", "ask", "mcp", strconv.Itoa(i)), "spec.permissions.ask.mcp[%d]: %s", i, msg)
			}
		}
		for _, provider := range sortedKeys(perm.Ask.Builtin) {
			var have []string
			if spec.Tools != nil {
				have = spec.Tools.Builtin[provider]
			}
			for i, tool := range perm.Ask.Builtin[provider] {
				if !slices.Contains(have, tool) {
					errorf(r.Pos("spec", "permissions", "ask", "builtin", provider, strconv.Itoa(i)),
						"spec.permissions.ask.builtin.%s[%d]: %q is not in spec.tools.builtin.%s", provider, i, tool, provider)
				}
			}
		}
	}

	diags = append(diags, passthrough(r, spec.Providers, "spec", "providers")...)
	return diags
}

// vaultRefs checks an agent's vault references and that its vaults grant
// every secret its MCP servers need. An agent without vaults gets its
// servers' secrets straight from the secret source, as before Vaults
// existed; validate suggests scoping them (ADR 0016).
func vaultRefs(set *config.Set, r *config.Resource, mcp map[string]*v1alpha1.MCPToolRef) diag.List {
	var diags diag.List
	spec := r.Agent().Spec
	refs := map[string]bool{}
	granted := map[string]bool{} // server + "/" + secretRef
	for i, v := range spec.Vaults {
		p := r.Pos("spec", "vaults", strconv.Itoa(i), "ref")
		if refs[v.Ref] {
			diags = append(diags, diag.Errorf(r.File, p, "spec.vaults[%d].ref: Vault %q is referenced twice", i, v.Ref))
			continue
		}
		refs[v.Ref] = true
		vr := set.Lookup(v1alpha1.KindVault, v.Ref)
		if vr == nil {
			if !set.Exists(v1alpha1.KindVault, v.Ref) {
				diags = append(diags, diag.Errorf(r.File, p, "spec.vaults[%d].ref: no Vault named %q", i, v.Ref))
			}
			continue
		}
		for _, c := range vr.Vault().Spec.Credentials {
			switch {
			case c.For.MCPServer != nil && c.OAuth != nil:
				granted[c.For.MCPServer.Ref+"/"] = true
			case c.For.MCPServer != nil:
				granted[c.For.MCPServer.Ref+"/"+c.SecretRef] = true
			}
		}
	}

	t := spec.Tools
	if t == nil {
		return diags
	}
	for i, ref := range t.MCP {
		srv := set.Lookup(v1alpha1.KindMcpServer, ref.Ref)
		if srv == nil || mcp[ref.Ref] != &t.MCP[i] {
			continue // missing or a duplicate, reported above
		}
		p := r.Pos("spec", "tools", "mcp", strconv.Itoa(i), "ref")
		if signsIn(srv.McpServer().Spec) {
			switch {
			case len(spec.Vaults) == 0:
				diags = append(diags, diag.Warnf(r.File, p, "spec.tools.mcp[%d]: McpServer %q signs in with MCP OAuth, and the agent gets the target's sign-in; grant it through a Vault credential with oauth in spec.vaults to scope it to this agent", i, ref.Ref))
			case !granted[ref.Ref+"/"]:
				diags = append(diags, diag.Errorf(r.File, p, "spec.tools.mcp[%d]: McpServer %q signs in with MCP OAuth, and none of the agent's vaults grants the sign-in; add a credential with oauth for that server", i, ref.Ref))
			}
		}
		secrets := resolve.ServerSecrets(srv.McpServer().Spec)
		if len(secrets) == 0 {
			continue
		}
		if len(spec.Vaults) == 0 {
			diags = append(diags, diag.Warnf(r.File, p, "spec.tools.mcp[%d]: McpServer %q gets %s straight from the secret source; grant it through a Vault in spec.vaults to scope it to this agent", i, ref.Ref, quoteList(secrets)))
			continue
		}
		for _, sec := range secrets {
			if !granted[ref.Ref+"/"+sec] {
				diags = append(diags, diag.Errorf(r.File, p, "spec.tools.mcp[%d]: McpServer %q needs secret %q, and none of the agent's vaults grants it for that server", i, ref.Ref, sec))
			}
		}
	}
	return diags
}

// signsIn reports whether the remote a server's agents connect to declares
// MCP OAuth (ADR 0025).
func signsIn(spec v1alpha1.McpServerSpec) bool {
	r := resolve.PreferredRemote(spec)
	return r != nil && r.OAuth != nil
}

// mcpServer checks what a server's remotes declare: one that signs in
// with MCP OAuth gets its Authorization header from the sign-in.
func mcpServer(r *config.Resource) diag.List {
	var diags diag.List
	for i, rem := range r.McpServer().Spec.Remotes {
		if rem.OAuth == nil {
			continue
		}
		for j, h := range rem.Headers {
			if strings.EqualFold(h.Name, "Authorization") {
				diags = append(diags, diag.Errorf(r.File, r.Pos("spec", "remotes", strconv.Itoa(i), "headers", strconv.Itoa(j), "name"),
					"spec.remotes[%d].headers[%d]: the remote signs in with oauth, which sets the Authorization header; remove the header or oauth", i, j))
			}
		}
	}
	return diags
}

// quoteList quotes names and joins them for a message.
func quoteList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = strconv.Quote(n)
	}
	if len(q) == 1 {
		return "secret " + q[0]
	}
	return "secrets " + strings.Join(q[:len(q)-1], ", ") + " and " + q[len(q)-1]
}

// askTarget explains why an ask entry names no tool the agent has, or
// returns "".
func askMCP(tool string, mcp map[string]*v1alpha1.MCPToolRef) string {
	server, name, isMCP := strings.Cut(tool, "/")
	if !isMCP {
		return fmt.Sprintf("%q isn't an MCP tool: name it as server/tool, and put built-in tools under permissions.ask.builtin", tool)
	}
	ref, ok := mcp[server]
	switch {
	case !ok:
		return fmt.Sprintf("%q names MCP server %q, which is not in spec.tools.mcp", tool, server)
	case name == "":
		return fmt.Sprintf("%q has no tool name after the slash", tool)
	case len(ref.AllowTools) > 0 && !slices.Contains(ref.AllowTools, name):
		return fmt.Sprintf("%q is not in the allowTools of %q", name, server)
	}
	return ""
}

// builtinTools checks spec.tools.builtin: each key names a provider this
// build has, and each tool is one its host has (ADR 0023).
func builtinTools(r *config.Resource, builtin v1alpha1.BuiltinTools) diag.List {
	var diags diag.List
	for _, provider := range sortedKeys(builtin) {
		known, ok := tools.For(provider)
		if !ok {
			diags = append(diags, diag.Errorf(r.File, r.KeyPos("spec", "tools", "builtin", provider),
				"spec.tools.builtin.%s: no provider named %q; this build has %s", provider, provider, strings.Join(tools.Providers(), ", ")))
			continue
		}
		for i, tool := range builtin[provider] {
			if !slices.Contains(known, tool) {
				diags = append(diags, diag.Errorf(r.File, r.Pos("spec", "tools", "builtin", provider, strconv.Itoa(i)),
					"spec.tools.builtin.%s[%d]: %s has no built-in tool %q%s; it has %s", provider, i, provider, tool, didYouMean(tool, known), strings.Join(known, ", ")))
			}
		}
	}
	return diags
}

// didYouMean suggests a known name that differs from tool only in case,
// such as Bash for bash.
func didYouMean(tool string, known []string) string {
	for _, k := range known {
		if strings.EqualFold(k, tool) {
			return fmt.Sprintf(" (did you mean %s?)", k)
		}
	}
	return ""
}

// narrowing checks that an override only takes access away from the agent
// (ADR 0004): it may keep fewer built-in tools, narrow a server's
// allowTools, and add tools to permissions.ask, but never add a tool.
func narrowing(r *config.Resource, name, provider string, agent v1alpha1.AgentSpec, o v1alpha1.AgentOverride) diag.List {
	var diags diag.List
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	field := "spec.overrides." + name

	// What the agent has on this target's provider, and what it keeps here.
	builtin := map[string]bool{}
	mcp := map[string]*v1alpha1.MCPToolRef{}
	if t := agent.Tools; t != nil {
		for _, b := range t.Builtin[provider] {
			builtin[b] = true
		}
		for i := range t.MCP {
			if _, dup := mcp[t.MCP[i].Ref]; !dup {
				mcp[t.MCP[i].Ref] = &t.MCP[i]
			}
		}
	}
	keptBuiltin, keptMCP := builtin, mcp

	if t := o.Tools; t != nil {
		if t.Builtin != nil {
			keptBuiltin = map[string]bool{}
			for i, b := range t.Builtin {
				if !builtin[b] {
					errorf(r.Pos("spec", "overrides", name, "tools", "builtin", strconv.Itoa(i)),
						"%s.tools.builtin[%d]: Agent %q doesn't have %q in spec.tools.builtin.%s, and an override can only remove tools", field, i, name, b, provider)
					continue
				}
				keptBuiltin[b] = true
			}
		}
		keptMCP = maps.Clone(mcp)
		seen := map[string]bool{}
		for i, m := range t.MCP {
			p := r.Pos("spec", "overrides", name, "tools", "mcp", strconv.Itoa(i), "ref")
			ref, ok := mcp[m.Ref]
			switch {
			case !ok:
				errorf(p, "%s.tools.mcp[%d].ref: Agent %q doesn't use McpServer %q, and an override can only remove tools", field, i, name, m.Ref)
				continue
			case seen[m.Ref]:
				errorf(p, "%s.tools.mcp[%d].ref: McpServer %q is narrowed twice", field, i, m.Ref)
				continue
			}
			seen[m.Ref] = true
			for j, tool := range m.AllowTools {
				if len(ref.AllowTools) > 0 && !slices.Contains(ref.AllowTools, tool) {
					errorf(r.Pos("spec", "overrides", name, "tools", "mcp", strconv.Itoa(i), "allowTools", strconv.Itoa(j)),
						"%s.tools.mcp[%d].allowTools[%d]: %q is not in Agent %q's allowTools of %q, and an override can only remove tools", field, i, j, tool, name, m.Ref)
				}
			}
			keptMCP[m.Ref] = &v1alpha1.MCPToolRef{Ref: m.Ref, AllowTools: m.AllowTools}
		}
	}

	if p := o.Permissions; p != nil && p.Ask != nil {
		for i, tool := range p.Ask.MCP {
			if askMCP(tool, keptMCP) != "" {
				errorf(r.Pos("spec", "overrides", name, "permissions", "ask", "mcp", strconv.Itoa(i)),
					"%s.permissions.ask.mcp[%d]: %q is not one of Agent %q's MCP tools in this target", field, i, tool, name)
			}
		}
		for i, tool := range p.Ask.Builtin {
			if !keptBuiltin[tool] {
				errorf(r.Pos("spec", "overrides", name, "permissions", "ask", "builtin", strconv.Itoa(i)),
					"%s.permissions.ask.builtin[%d]: %q is not one of Agent %q's built-in tools in this target", field, i, tool, name)
			}
		}
	}
	if w := o.Workspace; w != nil && w.Access == v1alpha1.AccessReadWrite && agent.Workspace != nil && agent.Workspace.Access == v1alpha1.AccessReadOnly {
		errorf(r.Pos("spec", "overrides", name, "workspace", "access"),
			"%s.workspace.access: Agent %q's workspace is read-only, and an override can only narrow access", field, name)
	}
	return diags
}

func target(set *config.Set, r *config.Resource) diag.List {
	var diags diag.List
	spec := r.Target().Spec
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	warnf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Warnf(r.File, p, format, args...))
	}

	selected := map[string]bool{}
	for _, a := range set.Kind(v1alpha1.KindAgent) {
		if resolve.Selected(&spec, a.Agent()) {
			selected[a.Name] = true
		}
	}
	if spec.Agents != nil && len(selected) == 0 {
		warnf(r.Pos("spec", "agents", "selector"), "spec.agents.selector matches no agents")
	}

	for _, name := range sortedKeys(spec.Overrides) {
		p := r.KeyPos("spec", "overrides", name)
		switch {
		case !set.Exists(v1alpha1.KindAgent, name):
			errorf(p, "spec.overrides: no Agent named %q", name)
		case set.Lookup(v1alpha1.KindAgent, name) == nil:
			// The agent exists but failed to load; its own errors say why.
		case !selected[name]:
			warnf(p, "spec.overrides: Agent %q is not selected by spec.agents.selector, so this override has no effect", name)
		}
		if a := set.Lookup(v1alpha1.KindAgent, name); a != nil {
			diags = append(diags, narrowing(r, name, spec.Provider, a.Agent().Spec, spec.Overrides[name])...)
		}
		diags = append(diags, passthrough(r, spec.Overrides[name].Providers, "spec", "overrides", name, "providers")...)
	}

	if t := spec.Telemetry; t != nil {
		for _, k := range sortedKeys(t.ResourceAttributes) {
			p := r.KeyPos("spec", "telemetry", "resourceAttributes", k)
			switch {
			case provider.ReservedAttribute(k):
				errorf(p, "spec.telemetry.resourceAttributes: %s is set by Solaria or the runtime and can't be replaced", k)
			case !provider.AttributeKey.MatchString(k):
				errorf(p, "spec.telemetry.resourceAttributes: %q is not a valid key: use letters, digits, '.', '_' and '-', starting with a letter or digit", k)
			}
		}
	}

	if in := spec.Inputs; in != nil && in.Workspace != nil && in.Workspace.Path != "" {
		if err := directory(resolve.InputPath(r.Dir(), in.Workspace.Path)); err != nil {
			errorf(r.Pos("spec", "inputs", "workspace", "path"), "spec.inputs.workspace.path: %v", err)
		}
	}
	diags = append(diags, setupInputs(set, r, selected)...)
	// A claude-code target writes into one person's own Claude Code, so
	// its state stays with them (ADR 0027). This is checked here, since a
	// shared backend is opened before any provider is asked.
	if spec.State != nil && spec.Provider == "claude-code" {
		errorf(r.Pos("spec", "state"), "spec.state: a claude-code target writes into one person's own Claude Code, so its state stays with them; remove spec.state")
	}
	if s := spec.Secrets; s != nil && s.Source == v1alpha1.SecretsEnv && s.Path != "" {
		errorf(r.Pos("spec", "secrets", "path"), "spec.secrets.path only applies when source is dotenv")
	}

	diags = append(diags, environments(set, r, selected)...)
	diags = append(diags, targetRoutines(set, r, selected)...)
	return diags
}

// environments checks a target's spec.environments: each entry names an
// Environment, at most one is the default, and every agent the target
// receives gets exactly one Environment (ADR 0020).
func environments(set *config.Set, r *config.Resource, selected map[string]bool) diag.List {
	var diags diag.List
	spec := r.Target().Spec
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	def := -1
	for i, e := range spec.Environments {
		at := func(path ...string) diag.Pos {
			return r.Pos(append([]string{"spec", "environments", strconv.Itoa(i)}, path...)...)
		}
		switch {
		case e.Ref == v1alpha1.DefaultEnvironment:
			errorf(at("ref"), "spec.environments[%d].ref: %s is the built-in sandbox, which agents get when spec.environments is omitted", i, e.Ref)
		case !set.Exists(v1alpha1.KindEnvironment, e.Ref):
			errorf(at("ref"), "spec.environments[%d].ref: no Environment named %q", i, e.Ref)
		}
		if e.Agents == nil {
			if def >= 0 {
				errorf(at(), "spec.environments[%d]: spec.environments[%d] is already the default; give one of them agents.selector", i, def)
			}
			def = i
			continue
		}
		if !slices.ContainsFunc(sortedKeys(selected), func(name string) bool {
			a := set.Lookup(v1alpha1.KindAgent, name)
			return a != nil && resolve.Matches(e.Agents, a.Agent())
		}) {
			diags = append(diags, diag.Warnf(r.File, at("agents", "selector"),
				"spec.environments[%d].agents.selector matches none of this target's agents", i))
		}
	}
	for _, name := range sortedKeys(selected) {
		a := set.Lookup(v1alpha1.KindAgent, name)
		if a == nil {
			continue
		}
		if _, err := resolve.EnvironmentFor(&spec, a.Agent()); err != nil {
			errorf(r.Pos("spec", "environments"), "spec.environments: %v", err)
		}
	}
	return diags
}

// environment checks an Environment: its name, its sandbox, and that a
// target uses it.
func environment(set *config.Set, r *config.Resource) diag.List {
	var diags diag.List
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	warnf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Warnf(r.File, p, format, args...))
	}
	if r.Name == v1alpha1.DefaultEnvironment {
		errorf(r.Pos("metadata", "name"), "metadata.name: %s is reserved for the built-in sandbox", r.Name)
	}
	sb := r.Environment().Spec
	if n := sb.Network; n != nil && n.Mode == v1alpha1.NetworkUnrestricted {
		if len(n.Allow) > 0 {
			warnf(r.Pos("spec", "network", "allow"), "spec.network.allow is ignored when mode is unrestricted")
		}
		if n.PackageManagers {
			warnf(r.Pos("spec", "network", "packageManagers"), "spec.network.packageManagers is ignored when mode is unrestricted")
		}
	}
	steps := map[string]int{}
	for i, st := range sb.Setup {
		if prev, dup := steps[st.Name]; dup {
			errorf(r.Pos("spec", "setup", strconv.Itoa(i), "name"), "spec.setup[%d].name: %q is also spec.setup[%d]", i, st.Name, prev)
		} else {
			steps[st.Name] = i
		}
		vars := map[string]bool{}
		for j, v := range st.Env {
			if vars[v.Name] {
				errorf(r.Pos("spec", "setup", strconv.Itoa(i), "env", strconv.Itoa(j), "name"), "spec.setup[%d].env[%d].name: %s is set twice in step %s", i, j, v.Name, st.Name)
			}
			vars[v.Name] = true
		}
	}
	if v1alpha1.IsDockerfilePath(sb.Image) {
		if err := regularFile(r.Dir(), sb.Image); err != nil {
			errorf(r.Pos("spec", "image"), "spec.image: %v", err)
		}
	}
	used := slices.ContainsFunc(set.Kind(v1alpha1.KindTarget), func(t *config.Resource) bool {
		return slices.ContainsFunc(t.Target().Spec.Environments, func(e v1alpha1.EnvironmentAssignment) bool { return e.Ref == r.Name })
	})
	if !used {
		warnf(r.Pos("metadata", "name"), "no Target references Environment %q", r.Name)
	}
	return diags
}

// passthrough warns about provider-specific fields: they are allowed, but
// make the resource less portable, and ADR 0004 says that must be visible.
// setupInputs checks a target's spec.inputs.setup.env against the setup
// steps of the Environments its agents get (ADR 0022): every variable a
// step requires is set, and every value set is one some step declares.
func setupInputs(set *config.Set, r *config.Resource, selected map[string]bool) diag.List {
	var diags diag.List
	spec := r.Target().Spec
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	var values []v1alpha1.KeyValue
	if in := spec.Inputs; in != nil && in.Setup != nil {
		values = in.Setup.Env
	}
	given := map[string]bool{}
	for i, kv := range values {
		if given[kv.Name] {
			errorf(r.Pos("spec", "inputs", "setup", "env", strconv.Itoa(i), "name"), "spec.inputs.setup.env[%d].name: %s is set twice", i, kv.Name)
		}
		given[kv.Name] = true
	}

	// The Environments this target's agents get, each once.
	var used []string
	for _, name := range sortedKeys(selected) {
		a := set.Lookup(v1alpha1.KindAgent, name)
		if a == nil {
			continue
		}
		i, err := resolve.EnvironmentFor(&spec, a.Agent())
		if err != nil || i < 0 {
			continue // environments reports a bad assignment
		}
		if ref := spec.Environments[i].Ref; !slices.Contains(used, ref) {
			used = append(used, ref)
		}
	}
	slices.Sort(used)

	declared := map[string]bool{}
	for _, ref := range used {
		e := set.Lookup(v1alpha1.KindEnvironment, ref)
		if e == nil {
			continue
		}
		for _, st := range e.Environment().Spec.Setup {
			for _, v := range st.Env {
				declared[v.Name] = true
				if v.Value == "" && v.SecretRef == "" && !given[v.Name] {
					errorf(r.Pos("spec", "environments"),
						"spec.inputs.setup.env: setup step %s of Environment %q needs %s, and this target doesn't set it", st.Name, ref, v.Name)
				}
			}
		}
	}
	for i, kv := range values {
		if !declared[kv.Name] {
			errorf(r.Pos("spec", "inputs", "setup", "env", strconv.Itoa(i), "name"),
				"spec.inputs.setup.env[%d].name: no setup step in this target's Environments declares %s", i, kv.Name)
		}
	}
	return diags
}

func passthrough(r *config.Resource, providers map[string]map[string]any, path ...string) diag.List {
	var diags diag.List
	field := strings.Join(path, ".")
	for _, name := range sortedKeys(providers) {
		diags = append(diags, diag.Warnf(r.File, r.KeyPos(append(slices.Clip(path), name)...),
			"%s.%s: fields for one provider make %s less portable", field, name, r.ID()))
	}
	return diags
}

func directory(path string) error {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("folder %s not found", path)
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is a file, not a folder", path)
	}
	return nil
}

func regularFile(dir, rel string) error {
	info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("file %q not found", rel)
	case err != nil:
		return err
	case info.IsDir():
		return fmt.Errorf("%q is a directory, not a file", rel)
	}
	return nil
}

// skillName follows the Agent Skills specification: lowercase letters,
// digits and single hyphens, at most 64 characters.
var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// skill checks an Agent Skills folder and returns the skill's name.
func skill(dir, rel string) (string, error) {
	folder := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Stat(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("skill folder %q not found", rel)
	case err != nil:
		return "", err
	case !info.IsDir():
		return "", fmt.Errorf("%q is a file; a skill is a folder holding SKILL.md", rel)
	}
	data, err := os.ReadFile(filepath.Join(folder, "SKILL.md"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("skill folder %q has no SKILL.md", rel)
	}
	if err != nil {
		return "", err
	}
	var fm struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	front, ok := frontMatter(data)
	if !ok {
		return "", fmt.Errorf("%s/SKILL.md has no YAML front matter", rel)
	}
	if err := yaml.Unmarshal(front, &fm); err != nil {
		return "", fmt.Errorf("%s/SKILL.md front matter: %w", rel, err)
	}
	folderName := filepath.Base(folder)
	switch {
	case fm.Name == "":
		return "", fmt.Errorf("%s/SKILL.md front matter has no name", rel)
	case len(fm.Name) > 64 || !skillName.MatchString(fm.Name):
		return "", fmt.Errorf("%s/SKILL.md: name %q must be lowercase letters, digits and hyphens, at most 64 characters", rel, fm.Name)
	case fm.Name != folderName:
		return "", fmt.Errorf("%s/SKILL.md: name %q must match the folder name %q", rel, fm.Name, folderName)
	case strings.TrimSpace(fm.Description) == "":
		return "", fmt.Errorf("%s/SKILL.md front matter has no description", rel)
	case len(fm.Description) > 1024:
		return "", fmt.Errorf("%s/SKILL.md: description is longer than 1024 characters", rel)
	}
	return fm.Name, nil
}

func frontMatter(data []byte) ([]byte, bool) {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		return nil, false
	}
	if bytes.HasPrefix(rest, []byte("---\n")) {
		return nil, true
	}
	front, _, ok := bytes.Cut(rest, []byte("\n---"))
	return front, ok
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
