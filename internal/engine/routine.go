package engine

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
)

// desiredRoutines resolves the routines the target lists (ADR 0024), each
// with the Environment and vaults the target gives its agent.
func (e *Engine) desiredRoutines(resolved []resolve.Routine, agents []resolve.Agent, target *config.Resource, placement string) ([]*provider.Routine, error) {
	spec := target.Target().Spec
	view := &provider.Environment{Target: target.Name, Dir: target.Dir(), Spec: &spec}
	out := make([]*provider.Routine, 0, len(resolved))
	for _, r := range resolved {
		i := slices.IndexFunc(agents, func(a resolve.Agent) bool { return a.ID() == r.Agent })
		if i < 0 {
			// validate reports it; plan can't run the routine without it.
			return nil, fmt.Errorf("%s runs %s, which Target %q doesn't receive", r.ID(), r.Agent, target.Name)
		}
		a := &agents[i]
		out = append(out, &provider.Routine{
			Routine:     r,
			Environment: a.Environment,
			Vaults:      slices.Sorted(maps.Keys(a.Definition.Vaults)),
			Env:         view,
			Placement:   placement,
		})
	}
	return out, nil
}

// validateRoutines fails a target that lists routines when its host has no
// scheduler Solaria can write to, and otherwise asks the provider what it
// can't schedule.
func (e *Engine) validateRoutines(ctx context.Context, prov provider.Provider, target *config.Resource, routines []*provider.Routine) diag.List {
	var diags diag.List
	rh, ok := prov.(provider.RoutineHost)
	for _, r := range routines {
		if !ok {
			i := slices.IndexFunc(target.Target().Spec.Routines, func(ref v1alpha1.RoutineRef) bool { return ref.Ref == r.Name })
			diags = append(diags, diag.Errorf(target.File, target.Pos("spec", "routines", strconv.Itoa(i), "ref"),
				"spec.routines[%d]: %s has no scheduler Solaria can write to, so %s can't run in this target; list it in a target whose provider schedules runs, such as managed-agents (ADR 0024)",
				i, prov.Name(), r.ID()))
			continue
		}
		for _, d := range rh.ValidateRoutine(ctx, r) {
			if d.File == "" {
				d.File = e.Set.Lookup(v1alpha1.KindRoutine, r.Name).File
			}
			diags = append(diags, d)
		}
	}
	return diags
}

// planRoutines plans the host's schedules (ADR 0024): one for each routine
// the target lists. A routine whose agent, Environment host object or
// vault gets a new version or host ID is updated too, so its schedule runs
// what apply bound.
func (e *Engine) planRoutines(ctx context.Context, plan *Plan, prov provider.Provider, desired []*provider.Routine, opts PlanOptions) error {
	st := plan.state
	rh, _ := prov.(provider.RoutineHost)
	seen := map[string]bool{}
	for _, r := range desired {
		id := r.ID()
		seen[id] = true
		prior := st.Routines[id]
		if prior != nil && (prior.Provider != plan.Provider || prior.Placement != plan.Placement) {
			step, err := rh.PlanRoutine(ctx, r, nil)
			if err != nil {
				return fmt.Errorf("plan %s: %w", id, err)
			}
			step.ID, step.Action, step.Prior = id, provider.Replace, prior
			step.Reason = fmt.Sprintf("moves from %s/%s to %s/%s", prior.Provider, prior.Placement, plan.Provider, plan.Placement)
			plan.Routines = append(plan.Routines, step)
			continue
		}
		var obs *provider.Observed
		if opts.Refresh && prior != nil {
			var err error
			if obs, err = rh.ReadRoutine(ctx, prior); err != nil {
				return fmt.Errorf("refresh %s: %w", id, err)
			}
		}
		gone := obs != nil && !obs.Exists
		planPrior := prior
		if gone {
			planPrior = nil // the provider must create it again
		}
		step, err := rh.PlanRoutine(ctx, r, planPrior)
		if err != nil {
			return fmt.Errorf("plan %s: %w", id, err)
		}
		step.ID, step.Prior = id, prior
		switch {
		case gone:
			step.Reason = joinReason(step.Reason, "deleted outside Solaria; it will be created again")
		case obs != nil && obs.RemoteHash != prior.RemoteHash:
			if step.Action == provider.NoOp {
				step.Action = provider.Update
			}
			step.Reason = joinReason(step.Reason, "changed outside Solaria since the last apply")
		}
		if step.Action != provider.Create {
			if why := plan.dependencyChange(r); why != "" {
				if step.Action == provider.NoOp {
					step.Action = provider.Update
				}
				step.Reason = joinReason(step.Reason, why)
			}
		}
		plan.Routines = append(plan.Routines, step)
	}
	for _, id := range st.RoutineIDs() {
		if seen[id] {
			continue
		}
		step := &provider.RoutinePlan{ID: id, Action: provider.Delete, Prior: st.Routines[id]}
		switch {
		case opts.Destroy:
		case e.Set.Lookup(v1alpha1.KindRoutine, name(id)) != nil:
			step.Reason = "this target no longer lists it"
		default:
			step.Reason = "no longer in the configuration"
		}
		plan.Routines = append(plan.Routines, step)
	}
	slices.SortFunc(plan.Routines, func(a, b *provider.RoutinePlan) int { return cmp.Compare(a.ID, b.ID) })
	return nil
}

// dependencyChange says why a routine must follow what it runs with: its
// agent gets a new version, or its Environment's host object or one of its
// vaults gets a new host ID. It returns "" when none does.
func (p *Plan) dependencyChange(r *provider.Routine) string {
	for _, s := range p.Steps {
		if s.ID == r.Agent && s.Action != provider.NoOp && s.Action != provider.Delete {
			return "runs " + r.Agent + "'s new version"
		}
	}
	renewed := func(a provider.Action) bool { return a == provider.Create || a == provider.Replace }
	for _, s := range p.Environments {
		if s.ID == v1alpha1.KindEnvironment+"/"+r.Environment && renewed(s.Action) {
			return "its agent's " + s.ID + " gets a new host object"
		}
	}
	for _, s := range p.Vaults {
		if slices.Contains(r.Vaults, name(s.ID)) && renewed(s.Action) {
			return "its agent's " + s.ID + " gets a new host object"
		}
	}
	return ""
}

// applyRoutine carries out a routine's step.
func (e *Engine) applyRoutine(ctx context.Context, plan *Plan, step *provider.RoutinePlan) error {
	st := plan.state
	switch step.Action {
	case provider.NoOp:
		return nil
	case provider.Delete, provider.Replace:
		old, err := e.routineHost(plan, step.Prior.Provider)
		if err != nil {
			return err
		}
		if err := old.DestroyRoutine(ctx, step.Prior); err != nil {
			return err
		}
		delete(st.Routines, step.ID)
		if step.Action == provider.Delete {
			return nil
		}
	}
	rh, err := e.routineHost(plan, plan.Provider)
	if err != nil {
		return err
	}
	r := step.Desired
	step.Agent = st.Agents[r.Agent]
	if step.Agent == nil {
		return fmt.Errorf("%s isn't applied", r.Agent)
	}
	step.Environment = st.Environments[v1alpha1.KindEnvironment+"/"+r.Environment]
	step.Vaults = nil
	for _, v := range r.Vaults {
		if entry := st.Vaults[v1alpha1.KindVault+"/"+v]; entry != nil {
			step.Vaults = append(step.Vaults, entry)
		}
	}
	applied, err := rh.ApplyRoutine(ctx, step)
	if applied != nil {
		p, _ := e.provider(plan, plan.Provider) // created by routineHost
		if st.Routines == nil {
			st.Routines = map[string]*state.RoutineEntry{}
		}
		st.Routines[step.ID] = &state.RoutineEntry{
			EnvironmentEntry: state.EnvironmentEntry{
				ID:              step.ID,
				Provider:        plan.Provider,
				ProviderVersion: p.Version(),
				Placement:       plan.Placement,
				Digest:          step.Digest,
				Config:          step.Config,
				Binding:         applied.Binding,
				RemoteHash:      applied.RemoteHash,
				Source:          e.Source,
				AppliedAt:       e.now(),
				AppliedBy:       e.Who,
			},
			RoutineDigest: r.Digest,
			Agent:         r.Agent,
			Cron:          r.Cron,
			Timezone:      r.Timezone,
		}
	}
	return err
}

// routineHost returns a provider whose host schedules runs.
func (e *Engine) routineHost(plan *Plan, name string) (provider.RoutineHost, error) {
	p, err := e.provider(plan, name)
	if err != nil {
		return nil, err
	}
	rh, ok := p.(provider.RoutineHost)
	if !ok {
		return nil, fmt.Errorf("provider %s has no scheduler Solaria can write to", name)
	}
	return rh, nil
}
