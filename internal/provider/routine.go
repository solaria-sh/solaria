package provider

import (
	"context"

	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
)

// RoutineHost is implemented by providers whose host schedules agent runs,
// such as Managed Agents with its deployments (ADR 0024). A target whose
// provider doesn't implement it can't run routines, and plan fails.
//
// The engine plans routines after the agents they run, creates and updates
// them after those agents, and deletes them before.
type RoutineHost interface {
	// ValidateRoutine reports what the host can't schedule, such as
	// provider fields it doesn't know, before any host call.
	ValidateRoutine(ctx context.Context, desired *Routine) []diag.Diagnostic
	// PlanRoutine decides what to do with a routine's host object. desired
	// is never nil; the engine plans deletes itself. Most providers start
	// from DefaultRoutinePlan.
	PlanRoutine(ctx context.Context, desired *Routine, prior *state.RoutineEntry) (*RoutinePlan, error)
	// ApplyRoutine creates or updates the host object. The plan's Agent,
	// Environment and Vaults hold the entries apply just wrote, so the
	// schedule runs the agent version apply bound.
	ApplyRoutine(ctx context.Context, p *RoutinePlan) (*Applied, error)
	// ReadRoutine looks up the host object, for refresh and drift.
	ReadRoutine(ctx context.Context, e *state.RoutineEntry) (*Observed, error)
	// DestroyRoutine removes or archives the host object.
	DestroyRoutine(ctx context.Context, e *state.RoutineEntry) error
}

// Routine is a Routine as its host sees it in one target.
type Routine struct {
	resolve.Routine
	// Environment is the name of the Environment the target gives the
	// routine's agent, and Vaults the agent's vaults, sorted.
	Environment string
	Vaults      []string
	// Env is the target the routine runs in.
	Env       *Environment
	Placement string
}

// RoutinePlan is what will happen to a routine's host object.
type RoutinePlan struct {
	ID     string
	Action Action
	// Desired is nil for a delete.
	Desired *Routine
	// Prior is nil for a create.
	Prior *state.RoutineEntry
	// Digest and Config describe the desired schedule in the provider's own
	// terms.
	Digest string
	Config map[string]any
	// Agent, Environment and Vaults are the state entries of what the
	// routine runs with, set by the engine just before ApplyRoutine.
	Agent       *state.Entry
	Environment *state.EnvironmentEntry
	Vaults      []*state.VaultEntry
	// Changes, Reason and Notes are as in Plan.
	Changes []Change
	Reason  string
	Notes   []string
}

// DefaultRoutinePlan compares a desired config with what was applied:
// create, update when the digest differs, otherwise nothing.
func DefaultRoutinePlan(desired *Routine, digest string, config map[string]any, prior *state.RoutineEntry) *RoutinePlan {
	p := &RoutinePlan{ID: desired.ID(), Desired: desired, Prior: prior, Digest: digest, Config: config}
	switch {
	case prior == nil:
		p.Action = Create
	case prior.Digest != digest:
		p.Action = Update
		p.Changes = DiffConfig(prior.Config, config)
	default:
		p.Action = NoOp
	}
	return p
}
