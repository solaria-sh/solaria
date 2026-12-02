// Package openbot applies agents to OpenBot, a desktop app that also runs
// as a self-hosted server (ADR 0026). OpenBot has no published interface
// for creating and changing agents from outside the app, but it imports
// agents from a .zip file. So apply writes that file for the agents it
// creates, and lists the steps the import can't do: pasting instructions,
// choosing the model, adding MCP servers, and every change to an agent
// that already exists.
//
// Each apply that has something to hand over writes
// .solaria/openbot/<target>/<serial>/, named by the state serial it
// writes: import.zip, STEPS.md, and the files the steps point at.
//
// The provider can't read OpenBot, so refresh finds nothing and changes
// made in the app never show as drift.
package openbot

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
	"github.com/solaria-sh/solaria/internal/version"
)

// Name of the provider.
const Name = "openbot"

// PlacementApp is the OpenBot app, on a desktop or a self-hosted server.
const PlacementApp = "app"

// Limits OpenBot puts on what it imports and saves.
const (
	maxDescription  = 2000
	maxTitle        = 120
	maxInstructions = 32000
	maxCron         = 255
	maxRoutineName  = 80
)

// Routine options, under a Routine's spec.providers.openbot, with OpenBot's
// own names and values.
var routineOptions = map[string][]string{
	"limitPolicy":  {"wait", "skip"},
	"missedPolicy": {"skip", "run-once"},
	"runIn":        {"chat", "thread"},
}

// New returns the provider.
func New(opts provider.Options) (provider.Provider, error) {
	serial := opts.NextSerial
	if serial < 1 {
		serial = 1
	}
	return &Provider{
		workDir: opts.WorkDir,
		dir:     filepath.Join(".solaria", Name, opts.Target, strconv.Itoa(serial)),
		target:  opts.Target,
		b:       newBundle(),
	}, nil
}

// Provider is the openbot provider. One instance lives for one plan and
// its apply, and collects what the apply hands over.
type Provider struct {
	workDir string
	// dir is the bundle's folder, relative to workDir.
	dir    string
	target string
	b      *bundle
}

// Name returns openbot.
func (p *Provider) Name() string { return Name }

// Version is the Solaria version: the provider ships with it.
func (p *Provider) Version() string { return version.Version }

// Placements returns app.
func (p *Provider) Placements() []string { return []string{PlacementApp} }

// Capabilities are what the import file and the steps can carry. OpenBot
// connects to MCP servers over stdio and streamable HTTP. Its agents run
// in their own workspace, with no sandbox Solaria describes, and it has no
// output schemas, approvals for unattended runs or limits Solaria can set.
func (p *Provider) Capabilities(string) provider.Capabilities {
	return provider.Capabilities{
		MCPTransports: []string{provider.TransportStdio, provider.TransportStreamableHTTP},
		Destroy:       provider.DestroyDelete,
	}
}

// Validate reports what OpenBot can't take.
func (p *Provider) Validate(_ context.Context, a *resolve.Agent) []diag.Diagnostic {
	var diags []diag.Diagnostic
	errorf := func(format string, args ...any) {
		diags = append(diags, diag.Errorf("", diag.Pos{}, "%s on openbot: %s", a.ID(), fmt.Sprintf(format, args...)))
	}
	d := a.Definition
	for _, k := range sortedKeys(d.Providers[Name]) {
		v := d.Providers[Name][k]
		switch k {
		case "title":
			s, ok := v.(string)
			if !ok {
				errorf("spec.providers.openbot.title must be text")
			} else if len([]rune(s)) > maxTitle {
				errorf("spec.providers.openbot.title is longer than OpenBot's %d characters", maxTitle)
			}
		default:
			errorf("spec.providers.openbot.%s isn't an OpenBot field; the provider knows title", k)
		}
	}
	if n := len([]rune(d.Description)); n > maxDescription {
		errorf("spec.description has %d characters, and OpenBot takes %d", n, maxDescription)
	}
	if n := len([]rune(instructions(d))); n > maxInstructions {
		errorf("the instructions have %d characters, and OpenBot takes %d", n, maxInstructions)
	}
	for _, name := range sortedKeys(d.Tools.MCP) {
		if d.Tools.MCP[name].AllowTools != nil {
			errorf("spec.tools.mcp %q narrows its tools, and OpenBot gives an agent every tool of a server it may use; remove the list or use another provider", name)
		}
	}
	for _, vn := range sortedKeys(d.Vaults) {
		for _, c := range d.Vaults[vn].Credentials {
			if c.Env != "" {
				errorf("Vault %q sets the variable %s, and OpenBot agents have no variables of their own; put it on the MCP server that needs it", vn, c.Env)
			}
		}
	}
	return diags
}

// Plan uses the default plan and notes what the person will do in
// OpenBot. A replace is a create here: the agent is new to OpenBot.
func (p *Provider) Plan(_ context.Context, desired *resolve.Agent, prior *state.Entry) (*provider.Plan, error) {
	pl := provider.DefaultPlan(desired, prior)
	if pl.Action == provider.NoOp {
		return pl, nil
	}
	w := agentWork(desired, priorOf(pl.Action, prior))
	if tasks := w.summary(); len(tasks) > 0 {
		pl.Notes = append(pl.Notes, "after apply, in OpenBot: "+strings.Join(tasks, ", "))
	} else {
		pl.Notes = append(pl.Notes, "nothing changes in OpenBot")
	}
	return pl, nil
}

// Apply adds the agent to what this apply hands over. Nothing reaches
// OpenBot until the person follows the steps.
func (p *Provider) Apply(_ context.Context, pl *provider.Plan) (*provider.Applied, error) {
	a := pl.Desired
	w := agentWork(a, priorOf(pl.Action, pl.Prior))
	p.b.addAgent(a, w)
	b := state.Binding{HostID: a.Name}
	if pl.Prior != nil && pl.Prior.Provider == Name {
		b.Outputs = pl.Prior.Binding.Outputs
	}
	if w.hasSteps() {
		b.Outputs = map[string]string{"steps": p.stepsFile()}
	}
	return &provider.Applied{Binding: b}, nil
}

// Read can't ask OpenBot, so it reports the agent as it was applied.
func (p *Provider) Read(_ context.Context, e *state.Entry) (*provider.Observed, error) {
	return &provider.Observed{Exists: true, RemoteHash: e.RemoteHash}, nil
}

// Destroy lists the step that deletes the agent in OpenBot.
func (p *Provider) Destroy(_ context.Context, e *state.Entry) error {
	p.b.removed = append(p.b.removed, e.Binding.HostID)
	return nil
}

// stepsFile is STEPS.md of this apply's bundle, relative to the project,
// with forward slashes.
func (p *Provider) stepsFile() string {
	return filepath.ToSlash(filepath.Join(p.dir, "STEPS.md"))
}

// priorOf is the definition to compare with: none when OpenBot gets a new
// agent.
func priorOf(action provider.Action, prior *state.Entry) *resolve.Definition {
	if action == provider.Create || action == provider.Replace || prior == nil || prior.Provider != Name {
		return nil
	}
	return &prior.Definition
}

// instructions joins an agent's instruction files the way they become one
// AGENTS.md.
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

func title(d resolve.Definition) string {
	s, _ := d.Providers[Name]["title"].(string)
	return s
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
