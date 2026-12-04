package claudecode

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
)

var update = flag.Bool("update", false, "rewrite golden files")

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s; run go test ./internal/providers/claudecode -update and review the diff\n--- got\n%s", name, path, got)
	}
}

var (
	github = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Remotes: []v1alpha1.MCPRemote{
		{Type: v1alpha1.RemoteSSE, URL: "https://example.com/sse"},
		{
			Type: v1alpha1.RemoteStreamableHTTP, URL: "https://api.githubcopilot.com/mcp/",
			Headers: []v1alpha1.KeyValue{{Name: "Authorization", SecretRef: "GITHUB_TOKEN"}, {Name: "X-Toolsets", Value: "repos,issues"}},
		},
	}}}
	linear = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Remotes: []v1alpha1.MCPRemote{{
		Type: v1alpha1.RemoteStreamableHTTP, URL: "https://mcp.linear.app/mcp",
		OAuth: &v1alpha1.RemoteOAuth{ClientID: "solaria-test"},
	}}}}
	legacy = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Remotes: []v1alpha1.MCPRemote{{
		Type: v1alpha1.RemoteSSE, URL: "https://legacy.example.com/sse",
	}}}}
	files = resolve.MCPServer{
		Spec: v1alpha1.McpServerSpec{Packages: []v1alpha1.MCPPackage{{
			RegistryType: v1alpha1.RegistryNPM, Identifier: "@modelcontextprotocol/server-filesystem", Version: "2026.1.14",
			PackageArguments:     []v1alpha1.MCPArgument{{Type: v1alpha1.ArgumentNamed, Name: "--root", Value: "/tmp/shared"}},
			EnvironmentVariables: []v1alpha1.KeyValue{{Name: "API_TOKEN", SecretRef: "FILES_TOKEN"}, {Name: "LOG", Value: "info"}},
		}}},
		AllowTools: []string{"list_directory", "read_file"},
	}
	fetch = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Packages: []v1alpha1.MCPPackage{{
		RegistryType: v1alpha1.RegistryPyPI, Identifier: "mcp-server-fetch", Version: "2026.6.1",
	}}}}
)

// agent builds an agent with a skill folder on disk.
func agent(t *testing.T, name string, mutate func(*resolve.Definition)) *resolve.Agent {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, c := range map[string]string{
		"SKILL.md":           "---\nname: review-checklist\ndescription: The team's review checklist\n---\nCheck tests,\r\nthen docs.\n",
		"scripts/collect.sh": "#!/bin/sh\necho collect\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := resolve.Definition{
		Description:  "Reviews pull requests against the team's checklist: tests, then docs",
		Instructions: []string{"You review pull requests.\n", "Be brief.\n\n"},
		Model:        resolve.Model{Preferred: "anthropic:claude-sonnet-5-5", Effort: v1alpha1.EffortHigh},
		Tools: resolve.Tools{
			Builtin: map[string][]string{Name: {"Glob", "Grep", "Read"}, "gitagent": {"read_file"}},
			MCP:     map[string]resolve.MCPServer{"github": github, "linear": linear, "legacy": legacy, "files": files, "fetch": fetch},
		},
		Skills: map[string]resolve.Skill{"review-checklist": {Files: map[string]string{
			"SKILL.md": "sha256:a", "scripts/collect.sh": "sha256:b",
		}}},
		Limits: resolve.Limits{MaxTurns: 40},
	}
	if mutate != nil {
		mutate(&d)
	}
	return &resolve.Agent{
		Name: name, Target: "mine", Provider: Name, Placement: PlacementUser,
		Env: &v1alpha1.TargetSpec{Provider: Name, Placement: PlacementUser}, EnvDir: t.TempDir(),
		SkillDirs: map[string]string{"review-checklist": dir}, Definition: d,
		ResolvedDigest: "sha256:" + name,
	}
}

func newProvider(t *testing.T, env map[string]string) (*Provider, string) {
	t.Helper()
	home := t.TempDir()
	return NewWithEnv(provider.Options{Target: "mine", WorkDir: t.TempDir()}, func(k string) string { return env[k] }, home), home
}

func TestRender(t *testing.T) {
	r, err := render(agent(t, "reviewer", nil))
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "reviewer", string(r.files["agents/reviewer.md"]))
	if got := string(r.files["skills/review-checklist/SKILL.md"]); !strings.Contains(got, "Check tests,\nthen docs.") {
		t.Errorf("SKILL.md keeps CRLF: %q", got)
	}
	if _, ok := r.files["skills/review-checklist/scripts/collect.sh"]; !ok {
		t.Error("the skill's script wasn't copied")
	}
	if got := strings.Join(r.owns, ","); got != "agents/reviewer.md,skills/review-checklist/" {
		t.Errorf("owns = %s", got)
	}
	if got := strings.Join(r.export, ","); got != "FILES_TOKEN,GITHUB_TOKEN" {
		t.Errorf("export = %s", got)
	}
	if got := strings.Join(r.signIns, ","); got != "linear" {
		t.Errorf("signIns = %s", got)
	}
}

func TestRenderNoTools(t *testing.T) {
	r, err := render(agent(t, "writer", func(d *resolve.Definition) {
		d.Tools = resolve.Tools{}
		d.Skills = nil
		d.Model = resolve.Model{Preferred: "anthropic:claude-haiku-5-5"}
		d.Limits = resolve.Limits{}
		d.Providers = map[string]resolve.ProviderFields{Name: {"claudeMd": true}}
	}))
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "writer", string(r.files["agents/writer.md"]))
}

func TestValidate(t *testing.T) {
	p, _ := newProvider(t, nil)
	a := agent(t, "reviewer", func(d *resolve.Definition) {
		d.Description = ""
		d.Permissions.Ask.MCP = []string{"github/create_issue"}
		d.Vaults = map[string]resolve.Vault{"ci": {Credentials: []resolve.Credential{{Name: "npm", SecretRef: "NPM_TOKEN", Env: "NPM_TOKEN"}}}}
		d.Tools.MCP["image"] = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Packages: []v1alpha1.MCPPackage{{RegistryType: "oci", Identifier: "example/mcp", Version: "1"}}}}
		d.Tools.MCP["linear"] = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Remotes: []v1alpha1.MCPRemote{{
			Type: v1alpha1.RemoteStreamableHTTP, URL: "https://mcp.linear.app/mcp", OAuth: &v1alpha1.RemoteOAuth{Scopes: []string{"read"}},
		}}}}
		d.Providers = map[string]resolve.ProviderFields{Name: {"memory": "user"}}
	})
	a.Environment, a.Sandbox = "box", &v1alpha1.SandboxSpec{}
	a.Env.Providers = map[string]map[string]any{Name: {"dir": "elsewhere", "platform": "x"}}
	a.Env.Inputs = &v1alpha1.InputsSpec{Setup: &v1alpha1.SetupInput{Env: []v1alpha1.KeyValue{{Name: "A", Value: "b"}}}}
	var got strings.Builder
	for _, d := range p.Validate(context.Background(), a) {
		got.WriteString(d.String() + "\n")
	}
	// The Target is checked once per run.
	for _, d := range p.Validate(context.Background(), agent(t, "other", nil)) {
		got.WriteString(d.String() + "\n")
	}
	checkGolden(t, "validate", got.String())
}

func TestApplyReadDestroy(t *testing.T) {
	ctx := context.Background()
	p, home := newProvider(t, nil)
	a := agent(t, "reviewer", nil)
	if diags := p.Validate(ctx, a); hasErrors(diags) {
		t.Fatal(diags)
	}
	pl, err := p.Plan(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(pl.Notes, "\n"); got != "writes ~/.claude/agents/reviewer.md and 1 skill folder in ~/.claude/skills\nsign in to MCP server linear with /mcp in Claude Code" {
		t.Errorf("notes:\n%s", got)
	}
	applied, err := p.Apply(ctx, pl)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".claude")
	b := applied.Binding
	if b.HostID != "~/.claude/agents/reviewer.md" || b.Outputs[outRoot] != root || b.Outputs[outRun] != "claude --agent reviewer" || b.Outputs[outExport] != "FILES_TOKEN, GITHUB_TOKEN" {
		t.Errorf("binding: %+v", b)
	}
	if inv := b.Invocation; inv == nil || strings.Join(inv.Argv, " ") != "claude --agent reviewer" || inv.Task.Flag != "-p" {
		t.Errorf("invocation: %+v", inv)
	}
	e := &state.Entry{ID: a.ID(), Provider: Name, Placement: PlacementUser, ResolvedDigest: a.ResolvedDigest, Binding: b, RemoteHash: applied.RemoteHash, Definition: a.Definition}

	obs, err := p.Read(ctx, e)
	if err != nil || !obs.Exists || obs.RemoteHash != applied.RemoteHash {
		t.Fatalf("read after apply: %+v, %v", obs, err)
	}
	if pl, err := p.Plan(ctx, a, e); err != nil || pl.Action != provider.NoOp {
		t.Fatalf("plan after apply: %+v, %v", pl, err)
	}

	// A hand edit to a skill is drift.
	if err := os.WriteFile(filepath.Join(root, "skills/review-checklist/SKILL.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if obs, _ := p.Read(ctx, e); !obs.Exists || obs.RemoteHash == applied.RemoteHash {
		t.Errorf("a changed skill isn't drift: %+v", obs)
	}
	// A missing agent file is a missing agent.
	if err := os.Remove(filepath.Join(root, "agents/reviewer.md")); err != nil {
		t.Fatal(err)
	}
	if obs, _ := p.Read(ctx, e); obs.Exists {
		t.Error("an agent without its file still exists")
	}

	if err := p.Destroy(ctx, e); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"agents", "skills"} {
		if exists(filepath.Join(root, gone)) {
			t.Errorf("destroy left %s", gone)
		}
	}
}

func TestPlanClash(t *testing.T) {
	ctx := context.Background()
	p, home := newProvider(t, map[string]string{})
	a := agent(t, "reviewer", nil)
	mine := filepath.Join(home, ".claude", "agents", "reviewer.md")
	if err := os.MkdirAll(filepath.Dir(mine), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mine, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := p.Plan(ctx, a, nil)
	if err == nil || err.Error() != "~/.claude/agents/reviewer.md exists and Solaria didn't write it; move it away, or rename the agent" {
		t.Fatalf("plan over a file Solaria didn't write: %v", err)
	}
}

// Two agents may write the same skill folder when it's the same skill;
// destroying one keeps the folder the other still writes.
func TestSharedSkill(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	p, home := newProvider(t, map[string]string{"CLAUDE_CONFIG_DIR": dir})
	a, b := agent(t, "a", nil), agent(t, "b", nil)
	for _, x := range []*resolve.Agent{a, b} {
		if diags := p.Validate(ctx, x); hasErrors(diags) {
			t.Fatal(diags)
		}
	}
	// The engine plans every agent before it applies any.
	var plans []*provider.Plan
	for _, x := range []*resolve.Agent{a, b} {
		pl, err := p.Plan(ctx, x, nil)
		if err != nil {
			t.Fatal(err)
		}
		plans = append(plans, pl)
	}
	var entries []*state.Entry
	for i, x := range []*resolve.Agent{a, b} {
		applied, err := p.Apply(ctx, plans[i])
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, &state.Entry{ID: x.ID(), Provider: Name, Binding: applied.Binding, RemoteHash: applied.RemoteHash})
	}
	if exists(filepath.Join(home, ".claude")) {
		t.Error("CLAUDE_CONFIG_DIR is set, and apply wrote to ~/.claude")
	}

	// A later run where only b is desired destroys a.
	p2, _ := newProvider(t, map[string]string{"CLAUDE_CONFIG_DIR": dir})
	p2.Validate(ctx, b)
	if err := p2.Destroy(ctx, entries[0]); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, "agents/a.md")) || !exists(filepath.Join(dir, "skills/review-checklist/SKILL.md")) {
		t.Error("destroying a removed b's skill or kept a's file")
	}

	// A skill that differs fails.
	c := agent(t, "c", func(d *resolve.Definition) {
		d.Skills["review-checklist"] = resolve.Skill{Files: map[string]string{"SKILL.md": "sha256:other"}}
	})
	if diags := p2.Validate(ctx, c); !hasErrors(diags) {
		t.Error("a different skill of the same name passed")
	}
}

func TestEditExclude(t *testing.T) {
	file := filepath.Join(t.TempDir(), "info", "exclude")
	if err := editExclude(file, []string{"/.claude/agents/a.md", "/.claude/skills/s/"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("*.log\n"+mustRead(t, file)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := editExclude(file, []string{"/.claude/agents/b.md", "/.claude/skills/s/"}, nil); err != nil {
		t.Fatal(err)
	}
	want := "*.log\n" + excludeHeader + "\n/.claude/agents/a.md\n/.claude/skills/s/\n/.claude/agents/b.md\n"
	if got := mustRead(t, file); got != want {
		t.Errorf("after adding:\n%s", got)
	}
	if err := editExclude(file, nil, []string{"/.claude/agents/a.md", "/.claude/skills/s/", "/.claude/agents/b.md"}); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, file); got != "*.log\n" {
		t.Errorf("after removing:\n%s", got)
	}
}

func TestShellPath(t *testing.T) {
	for p, want := range map[string]string{
		"/home/me/work/repo":   "~/work/repo",
		"/home/me/my repo":     "'/home/me/my repo'",
		"/srv/agents":          "/srv/agents",
		"/srv/it's":            `'/srv/it'\''s'`,
		"/home/me/work/a$b":    "'/home/me/work/a$b'",
		"/home/mean/elsewhere": "/home/mean/elsewhere",
	} {
		if got := shellPath(p, "/home/me"); got != want {
			t.Errorf("shellPath(%q) = %s, want %s", p, got, want)
		}
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func hasErrors(diags []diag.Diagnostic) bool { return diag.List(diags).HasErrors() }
