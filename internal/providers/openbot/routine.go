package openbot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/state"
)

// optionLabels are OpenBot's words for a routine's options and values, so
// a step names what the person sees.
var optionLabels = map[string]struct {
	label  string
	values map[string]string
}{
	"limitPolicy":  {"If the account is at its limit", map[string]string{"wait": "Wait and run after the reset", "skip": "Skip this run"}},
	"missedPolicy": {"If OpenBot was closed at the scheduled time", map[string]string{"skip": "Skip this run", "run-once": "Run once when OpenBot opens"}},
	"runIn":        {"Run in a separate thread", map[string]string{"chat": "off", "thread": "on"}},
}

// ValidateRoutine checks the routine's OpenBot options and what OpenBot
// takes.
func (p *Provider) ValidateRoutine(_ context.Context, r *provider.Routine) []diag.Diagnostic {
	var diags []diag.Diagnostic
	errorf := func(format string, args ...any) {
		diags = append(diags, diag.Errorf("", diag.Pos{}, "%s on openbot: %s", r.ID(), fmt.Sprintf(format, args...)))
	}
	for _, k := range sortedKeys(r.Provider) {
		allowed, ok := routineOptions[k]
		if !ok {
			errorf("spec.providers.openbot.%s isn't an OpenBot routine option; it knows %s", k, strings.Join(sortedKeys(routineOptions), ", "))
			continue
		}
		if v, _ := r.Provider[k].(string); !slices.Contains(allowed, v) {
			errorf("spec.providers.openbot.%s must be %s", k, strings.Join(allowed, " or "))
		}
	}
	if len(r.Cron) > maxCron {
		errorf("the cron expression is longer than OpenBot's %d characters", maxCron)
	}
	if len(r.Name) > maxRoutineName {
		errorf("the name is longer than OpenBot's %d characters", maxRoutineName)
	}
	return diags
}

// routineConfig is what state keeps of a routine, and plans compare.
func routineConfig(r *provider.Routine) map[string]any {
	c := map[string]any{
		"agent":    agentName(r.Agent),
		"cron":     r.Cron,
		"timezone": r.Timezone,
		"task":     r.Task,
	}
	if len(r.Provider) > 0 {
		c["options"] = r.Provider
	}
	return c
}

// PlanRoutine uses the default plan and notes what the person will do.
func (p *Provider) PlanRoutine(_ context.Context, r *provider.Routine, prior *state.RoutineEntry) (*provider.RoutinePlan, error) {
	pl := provider.DefaultRoutinePlan(r, r.Digest, routineConfig(r), prior)
	switch pl.Action {
	case provider.Create:
		pl.Notes = append(pl.Notes, "after apply, in OpenBot: add it to "+agentName(r.Agent)+", or the import file does when the agent is new")
	case provider.Update:
		pl.Notes = append(pl.Notes, "after apply, in OpenBot: edit it")
	}
	return pl, nil
}

// ApplyRoutine adds the routine to what this apply hands over.
func (p *Provider) ApplyRoutine(_ context.Context, pl *provider.RoutinePlan) (*provider.Applied, error) {
	it := &routineItem{name: pl.Desired.Name, desired: pl.Desired, config: pl.Config}
	if pl.Prior != nil && pl.Prior.Provider == Name && pl.Action == provider.Update {
		it.prior = pl.Prior.Config
	}
	p.b.routines = append(p.b.routines, it)
	b := state.Binding{HostID: pl.Desired.Name}
	if pl.Prior != nil && pl.Prior.Provider == Name {
		b.Outputs = pl.Prior.Binding.Outputs
	}
	if len(it.ops()) > 0 {
		b.Outputs = map[string]string{"steps": p.stepsFile()}
	}
	return &provider.Applied{Binding: b}, nil
}

// ReadRoutine can't ask OpenBot, so it reports the routine as it was
// applied.
func (p *Provider) ReadRoutine(_ context.Context, e *state.RoutineEntry) (*provider.Observed, error) {
	return &provider.Observed{Exists: true, RemoteHash: e.RemoteHash}, nil
}

// DestroyRoutine lists the step that deletes the routine.
func (p *Provider) DestroyRoutine(_ context.Context, e *state.RoutineEntry) error {
	p.b.routines = append(p.b.routines, &routineItem{name: e.Binding.HostID, prior: e.Config})
	return nil
}

// routineItem is one routine an apply adds, changes or deletes.
type routineItem struct {
	name string
	// desired is nil for a delete.
	desired *provider.Routine
	// config is the desired config, prior the applied one: nil for a new
	// routine.
	config, prior map[string]any
}

// routineOp is one change in one agent: a routine that moves to another
// agent is deleted in one and added in the other.
type routineOp struct {
	agent             string
	add, edit, remove bool
}

func (r *routineItem) ops() []routineOp {
	switch {
	case r.desired == nil:
		return []routineOp{{agent: str(r.prior, "agent"), remove: true}}
	case r.prior == nil:
		return []routineOp{{agent: str(r.config, "agent"), add: true}}
	case str(r.prior, "agent") != str(r.config, "agent"):
		return []routineOp{{agent: str(r.prior, "agent"), remove: true}, {agent: str(r.config, "agent"), add: true}}
	case len(r.changes()) > 0:
		return []routineOp{{agent: str(r.config, "agent"), edit: true}}
	}
	return nil
}

// changes lists what differs from the applied routine, by config key.
func (r *routineItem) changes() []string {
	var out []string
	for _, k := range []string{"cron", "timezone", "task"} {
		if str(r.prior, k) != str(r.config, k) {
			out = append(out, k)
		}
	}
	if !sameOptions(options(r.prior), options(r.config)) {
		out = append(out, "options")
	}
	return out
}

// manifestRoutine is a routine as OpenBot's import file holds it. Its
// cron expression becomes a custom schedule.
func manifestRoutine(r *provider.Routine) map[string]any {
	return map[string]any{
		"name":        r.Name,
		"instruction": r.Task,
		"active":      true,
		"timezone":    r.Timezone,
		"schedule":    map[string]any{"kind": "custom", "expression": r.Cron},
	}
}

// routineStep lists the steps that add or edit a routine on an agent
// OpenBot already has.
func (p *Provider) routineStep(f files, r *routineItem, op routineOp) []string {
	d := r.desired
	task := "routines/" + r.name + ".md"
	schedule := fmt.Sprintf("a custom schedule %q in %s", d.Cron, d.Timezone)
	if op.add {
		f[task] = taskFile(d.Task)
		s := fmt.Sprintf("%s: in its Routines, add the routine %s with %s; for its instruction, paste the contents of %s.", op.agent, r.name, schedule, p.rel(task))
		return append([]string{s}, r.optionSteps(op.agent, nil)...)
	}
	var parts []string
	for _, c := range r.changes() {
		switch c {
		case "cron", "timezone":
			if !slices.Contains(parts, "schedule") {
				parts = append(parts, "schedule")
			}
		case "task":
			f[task] = taskFile(d.Task)
			parts = append(parts, "instruction")
		}
	}
	var out []string
	if len(parts) > 0 {
		var what []string
		for _, part := range parts {
			switch part {
			case "schedule":
				what = append(what, "the schedule to "+schedule)
			case "instruction":
				what = append(what, "the instruction to the contents of "+p.rel(task))
			}
		}
		out = append(out, fmt.Sprintf("%s: in its Routines, edit the routine %s: change %s.", op.agent, r.name, strings.Join(what, ", and ")))
	}
	return append(out, r.optionSteps(op.agent, options(r.prior))...)
}

// optionSteps lists the options to set by hand: the import file and the
// routine form leave them at OpenBot's defaults. prior are the options
// already applied, which need no step.
func (r *routineItem) optionSteps(agent string, prior map[string]any) []string {
	want := options(r.config)
	var out []string
	for _, k := range sortedKeys(optionLabels) {
		v, _ := want[k].(string)
		old, _ := prior[k].(string)
		if v == old {
			continue
		}
		l := optionLabels[k]
		if v == "" {
			out = append(out, fmt.Sprintf("%s: in the routine %s, Solaria no longer sets %q; set it as you like.", agent, r.name, l.label))
			continue
		}
		out = append(out, fmt.Sprintf("%s: in the routine %s, set %q to %q.", agent, r.name, l.label, l.values[v]))
	}
	return out
}

// taskFile is a routine's task as a file: text ending in a newline.
func taskFile(task string) []byte {
	if !strings.HasSuffix(task, "\n") {
		task += "\n"
	}
	return []byte(task)
}

func options(c map[string]any) map[string]any {
	o, _ := c["options"].(map[string]any)
	return o
}

func sameOptions(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if fmt.Sprint(b[k]) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

func str(c map[string]any, k string) string {
	s, _ := c[k].(string)
	return s
}

// agentName turns a logical ID, Agent/<name>, into the name.
func agentName(id string) string {
	_, n, ok := strings.Cut(id, "/")
	if !ok {
		return id
	}
	return n
}

var _ provider.RoutineHost = (*Provider)(nil)

var _ provider.Finisher = (*Provider)(nil)
