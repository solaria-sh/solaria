package validate

import (
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the IANA database in the binary, so every machine agrees

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/cron"
	"github.com/solaria-sh/solaria/internal/diag"
)

// routine checks a Routine's agent, schedule and task (ADR 0024).
func routine(set *config.Set, r *config.Resource) diag.List {
	var diags diag.List
	spec := r.Routine().Spec
	errorf := func(p diag.Pos, format string, args ...any) {
		diags = append(diags, diag.Errorf(r.File, p, format, args...))
	}
	if !set.Exists(v1alpha1.KindAgent, spec.Agent.Ref) {
		errorf(r.Pos("spec", "agent", "ref"), "spec.agent.ref: no Agent named %q", spec.Agent.Ref)
	}
	if _, err := cron.Parse(spec.Schedule.Cron); err != nil {
		errorf(r.Pos("spec", "schedule", "cron"), "spec.schedule.cron: %v", err)
	}
	if _, err := LoadTimezone(spec.Schedule.Timezone); err != nil {
		errorf(r.Pos("spec", "schedule", "timezone"), "spec.schedule.timezone: %v", err)
	}
	switch t := spec.Task; {
	case t.Text != "" && t.File != "":
		errorf(r.Pos("spec", "task"), "spec.task: set text or file, not both")
	case t.Text == "" && t.File == "":
		errorf(r.Pos("spec", "task"), "spec.task: set text, the message that starts each run, or file, a Markdown file holding it")
	case t.File != "":
		if err := regularFile(r.Dir(), t.File); err != nil {
			errorf(r.Pos("spec", "task", "file"), "spec.task.file: %v", err)
		}
	}
	diags = append(diags, passthrough(r, spec.Providers, "spec", "providers")...)
	return diags
}

// LoadTimezone reads an IANA timezone name. Local, which means a different
// zone on each machine, isn't one.
func LoadTimezone(name string) (*time.Location, error) {
	if name == "" || name == "Local" {
		return nil, errTimezone(name)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, errTimezone(name)
	}
	return loc, nil
}

type errTimezone string

func (e errTimezone) Error() string {
	return strconv.Quote(string(e)) + " isn't an IANA timezone; use a name such as America/Sao_Paulo or UTC"
}

// targetRoutines checks a target's spec.routines: each names a Routine
// once, and that routine's agent is one the target receives.
func targetRoutines(set *config.Set, r *config.Resource, selected map[string]bool) diag.List {
	var diags diag.List
	seen := map[string]int{}
	for i, ref := range r.Target().Spec.Routines {
		p := r.Pos("spec", "routines", strconv.Itoa(i), "ref")
		where := "spec.routines[" + strconv.Itoa(i) + "]"
		if prev, dup := seen[ref.Ref]; dup {
			diags = append(diags, diag.Errorf(r.File, p, "%s: Routine %q is also spec.routines[%d]", where, ref.Ref, prev))
			continue
		}
		seen[ref.Ref] = i
		rt := set.Lookup(v1alpha1.KindRoutine, ref.Ref)
		switch {
		case !set.Exists(v1alpha1.KindRoutine, ref.Ref):
			diags = append(diags, diag.Errorf(r.File, p, "%s: no Routine named %q", where, ref.Ref))
		case rt == nil:
			// It failed to load; its own errors say why.
		case set.Lookup(v1alpha1.KindAgent, rt.Routine().Spec.Agent.Ref) != nil && !selected[rt.Routine().Spec.Agent.Ref]:
			diags = append(diags, diag.Errorf(r.File, p, "%s: Routine %q runs Agent %q, which this target doesn't receive; select the agent in spec.agents, or list the routine in a target that has it",
				where, ref.Ref, rt.Routine().Spec.Agent.Ref))
		}
	}
	return diags
}

// routineTargets warns about a routine that runs in more than one target,
// or in none.
func routineTargets(set *config.Set) diag.List {
	var diags diag.List
	listed := map[string][]string{}
	for _, t := range set.Kind(v1alpha1.KindTarget) {
		for _, ref := range t.Target().Spec.Routines {
			if !slices.Contains(listed[ref.Ref], t.Name) {
				listed[ref.Ref] = append(listed[ref.Ref], t.Name)
			}
		}
	}
	for _, r := range set.Kind(v1alpha1.KindRoutine) {
		targets := listed[r.Name]
		slices.Sort(targets)
		p := r.Pos("metadata", "name")
		switch {
		case len(targets) == 0:
			diags = append(diags, diag.Warnf(r.File, p, "%s is listed by no target, so it never runs; list it in the spec.routines of the target that should run it", r.ID()))
		case len(targets) > 1:
			diags = append(diags, diag.Warnf(r.File, p, "%s is listed by targets %s, so it runs in each of them", r.ID(), strings.Join(targets, ", ")))
		}
	}
	return diags
}
