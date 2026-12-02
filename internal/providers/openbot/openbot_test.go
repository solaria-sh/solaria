package openbot

import (
	"archive/zip"
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
)

var update = flag.Bool("update", false, "rewrite golden files")

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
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
		t.Errorf("%s differs from %s; run go test ./internal/providers/openbot -update and review the diff\n--- got\n%s", name, path, got)
	}
}

var linear = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Remotes: []v1alpha1.MCPRemote{{
	Type: v1alpha1.RemoteStreamableHTTP, URL: "https://mcp.linear.app/mcp",
	Headers: []v1alpha1.KeyValue{{Name: "X-Team", Value: "core"}},
}}}}

var github = resolve.MCPServer{Spec: v1alpha1.McpServerSpec{Remotes: []v1alpha1.MCPRemote{{
	Type: v1alpha1.RemoteStreamableHTTP, URL: "https://api.githubcopilot.com/mcp/",
}}}}

// agent builds an agent with a skill folder on disk.
func agent(t *testing.T, name string, mutate func(*resolve.Definition)) *resolve.Agent {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: triage\ndescription: Triage\n---\nLabel it.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := resolve.Definition{
		Description:  "Takes the queue to ready",
		Instructions: []string{"You triage.\n", "Oldest first.\n"},
		Model:        resolve.Model{Preferred: "anthropic:claude-sonnet-5-5"},
		Tools:        resolve.Tools{MCP: map[string]resolve.MCPServer{"linear": linear}},
		Skills:       map[string]resolve.Skill{"triage": {Files: map[string]string{"SKILL.md": "sha256:x"}}},
		Providers:    map[string]resolve.ProviderFields{Name: {"title": "Triage lead"}},
		Vaults: map[string]resolve.Vault{"team": {Credentials: []resolve.Credential{
			{Name: "linear", SecretRef: "LINEAR_TOKEN", MCPServer: "linear"},
		}}},
	}
	if mutate != nil {
		mutate(&d)
	}
	return &resolve.Agent{
		Name: name, Provider: Name, Placement: PlacementApp,
		SkillDirs: map[string]string{"triage": dir}, Definition: d,
		ResolvedDigest: "sha256:" + name + fmt.Sprint(len(d.Instructions)),
	}
}

func routine(name, agentName, cron string, opts map[string]any) *provider.Routine {
	return &provider.Routine{Routine: resolve.Routine{
		Name: name, Agent: v1alpha1.KindAgent + "/" + agentName, Digest: "sha256:" + name + cron,
		RoutineDefinition: resolve.RoutineDefinition{Agent: agentName, Cron: cron, Timezone: "UTC", Task: "Triage the queue.", Provider: opts},
	}}
}

func newProvider(t *testing.T, serial int) (*Provider, string) {
	t.Helper()
	dir := t.TempDir()
	p, err := New(provider.Options{Target: "mine", WorkDir: dir, NextSerial: serial})
	if err != nil {
		t.Fatal(err)
	}
	return p.(*Provider), dir
}

func apply(t *testing.T, p *Provider, a *resolve.Agent, prior *state.Entry) *state.Entry {
	t.Helper()
	ctx := context.Background()
	pl, err := p.Plan(ctx, a, prior)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := p.Apply(ctx, pl)
	if err != nil {
		t.Fatal(err)
	}
	return &state.Entry{ID: a.ID(), Provider: Name, Placement: PlacementApp, ResolvedDigest: a.ResolvedDigest, Binding: applied.Binding, Definition: a.Definition}
}

func applyRoutine(t *testing.T, p *Provider, r *provider.Routine, prior *state.RoutineEntry) *state.RoutineEntry {
	t.Helper()
	ctx := context.Background()
	pl, err := p.PlanRoutine(ctx, r, prior)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := p.ApplyRoutine(ctx, pl)
	if err != nil {
		t.Fatal(err)
	}
	return &state.RoutineEntry{EnvironmentEntry: state.EnvironmentEntry{
		ID: r.ID(), Provider: Name, Digest: pl.Digest, Config: pl.Config, Binding: applied.Binding,
	}, Agent: r.Agent}
}

// handoff runs Finish and renders the bundle: every file, with the import
// file's entries listed and its manifest shown.
func handoff(t *testing.T, p *Provider, dir string) string {
	t.Helper()
	h, err := p.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var s strings.Builder
	if h == nil {
		return "(nothing to hand over)\n"
	}
	fmt.Fprintf(&s, "=== handoff %s, %s\n", h.Title, h.File)
	root := filepath.Join(dir, p.dir)
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if filepath.Ext(path) != ".zip" {
			fmt.Fprintf(&s, "=== %s\n%s", filepath.ToSlash(rel), b)
			return nil
		}
		zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			return err
		}
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			content, _ := io.ReadAll(rc)
			_ = rc.Close()
			fmt.Fprintf(&s, "=== %s: %s\n%s", filepath.ToSlash(rel), f.Name, content)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s.String()
}

func TestCreate(t *testing.T) {
	p, dir := newProvider(t, 1)
	apply(t, p, agent(t, "triager", nil), nil)
	apply(t, p, agent(t, "writer", func(d *resolve.Definition) {
		d.Skills, d.Vaults, d.Providers = nil, nil, nil
		d.Model.Effort = "low"
		d.Tools.MCP = map[string]resolve.MCPServer{"linear": linear, "github": github}
	}), nil)
	applyRoutine(t, p, routine("triage", "triager", "0 9 * * 1-5", map[string]any{"missedPolicy": "run-once", "runIn": "thread"}), nil)
	checkGolden(t, "create", handoff(t, p, dir))
}

func TestUpdate(t *testing.T) {
	first, _ := newProvider(t, 1)
	triager := apply(t, first, agent(t, "triager", nil), nil)
	writer := apply(t, first, agent(t, "writer", nil), nil)
	triage := applyRoutine(t, first, routine("triage", "triager", "0 9 * * 1-5", map[string]any{"limitPolicy": "wait"}), nil)
	weekly := applyRoutine(t, first, routine("weekly", "writer", "0 9 * * 1", nil), nil)
	nightly := applyRoutine(t, first, routine("nightly", "writer", "0 2 * * *", nil), nil)

	p, dir := newProvider(t, 2)
	// triager loses its skill, changes model and title, edits a server
	// and swaps another.
	apply(t, p, agent(t, "triager", func(d *resolve.Definition) {
		d.Skills = nil
		d.Model.Preferred = "anthropic:claude-opus-5-5"
		d.Providers[Name]["title"] = "Queue lead"
		moved := linear
		moved.Spec.Remotes = []v1alpha1.MCPRemote{{Type: v1alpha1.RemoteStreamableHTTP, URL: "https://mcp.linear.app/v2", OAuth: &v1alpha1.RemoteOAuth{}}}
		d.Tools.MCP = map[string]resolve.MCPServer{"linear": moved, "github": github}
	}), triager)
	// writer goes; its routine weekly moves to triager, nightly goes too.
	if err := p.Destroy(context.Background(), writer); err != nil {
		t.Fatal(err)
	}
	if err := p.DestroyRoutine(context.Background(), nightly); err != nil {
		t.Fatal(err)
	}
	applyRoutine(t, p, routine("weekly", "triager", "0 9 * * 1", nil), weekly)
	// triage drops its option and changes time.
	applyRoutine(t, p, routine("triage", "triager", "0 10 * * 1-5", nil), triage)
	checkGolden(t, "update", handoff(t, p, dir))
}

func TestNothingToHandOver(t *testing.T) {
	first, _ := newProvider(t, 1)
	prior := apply(t, first, agent(t, "triager", nil), nil)
	p, dir := newProvider(t, 2)
	// Only the limits change: nothing to do in OpenBot.
	a := agent(t, "triager", func(d *resolve.Definition) { d.Limits.MaxTurns = 5 })
	a.ResolvedDigest += "-limits"
	pl, err := p.Plan(context.Background(), a, prior)
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Notes) != 1 || pl.Notes[0] != "nothing changes in OpenBot" {
		t.Errorf("notes = %q", pl.Notes)
	}
	applied, err := p.Apply(context.Background(), pl)
	if err != nil {
		t.Fatal(err)
	}
	if got := applied.Binding.Outputs["steps"]; got != prior.Binding.Outputs["steps"] {
		t.Errorf("steps output = %q, want the prior apply's %q", got, prior.Binding.Outputs["steps"])
	}
	if got := handoff(t, p, dir); got != "(nothing to hand over)\n" {
		t.Errorf("handoff = %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, p.dir)); !os.IsNotExist(err) {
		t.Errorf("the bundle folder exists: %v", err)
	}
}

func TestValidate(t *testing.T) {
	p, _ := newProvider(t, 1)
	a := agent(t, "triager", func(d *resolve.Definition) {
		d.Providers[Name] = map[string]any{"title": strings.Repeat("x", maxTitle+1), "avatar": "me.png"}
		d.Description = strings.Repeat("d", maxDescription+1)
		d.Instructions = []string{strings.Repeat("i", maxInstructions+1)}
		d.Tools.MCP["linear"] = resolve.MCPServer{Spec: linear.Spec, AllowTools: []string{"list"}}
		d.Vaults["env"] = resolve.Vault{Credentials: []resolve.Credential{{Name: "x", SecretRef: "X", Env: "X"}}}
	})
	var got strings.Builder
	for _, d := range p.Validate(context.Background(), a) {
		fmt.Fprintln(&got, d.Message)
	}
	for _, d := range p.ValidateRoutine(context.Background(), routine("triage", "triager", "0 9 * * *", map[string]any{"limitPolicy": "later", "when": "now"})) {
		fmt.Fprintln(&got, d.Message)
	}
	checkGolden(t, "validate", got.String())
}
