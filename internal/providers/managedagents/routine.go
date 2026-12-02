package managedagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"

	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/digest"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/state"
)

var _ provider.RoutineHost = (*Provider)(nil)

// routineOwnedFields are the deployment fields Solaria sets from the
// Routine and what its agent runs with. A routine's providers.managed-agents
// may set any other, such as budget.
var routineOwnedFields = []string{
	"agent", "description", "environment_id", "initial_events", "metadata", "name", "schedule", "vault_ids",
}

func routineWhere(r *provider.Routine) string {
	return fmt.Sprintf("%s on %s/%s", r.ID(), Name, r.Placement)
}

// deploymentName is the deployment's name: one per Routine and target.
func deploymentName(r *provider.Routine, s settings) string {
	return s.namePrefix + r.Env.Target + "/" + r.Name
}

// ValidateRoutine refuses provider fields Solaria sets itself.
func (p *Provider) ValidateRoutine(_ context.Context, r *provider.Routine) []diag.Diagnostic {
	var diags diag.List
	for _, k := range slices.Sorted(maps.Keys(r.Provider)) {
		if slices.Contains(routineOwnedFields, k) {
			diags = append(diags, diag.Errorf("", diag.Pos{}, "%s: providers.%s.%s is set from the routine; change spec.%s instead",
				routineWhere(r), Name, k, routineField(k)))
		}
	}
	return diags
}

// routineField names the part of a Routine a deployment field comes from.
func routineField(k string) string {
	switch k {
	case "agent", "environment_id", "vault_ids":
		return "agent"
	case "initial_events":
		return "task"
	case "schedule":
		return "schedule"
	case "description":
		return "description"
	default:
		return "metadata.name"
	}
}

// routineConfig is a deployment as Solaria applies it, apart from the
// host IDs of what it runs with: the engine updates the routine whenever
// those change.
func routineConfig(r *provider.Routine, s settings) map[string]any {
	cfg := map[string]any{
		"name":     deploymentName(r, s),
		"agent":    r.Agent,
		"cron":     r.Cron,
		"timezone": r.Timezone,
		// The task can be long; plans show that it changed, not the text.
		"task": digest.Bytes([]byte(r.Task)),
	}
	if r.Description != "" {
		cfg["description"] = r.Description
	}
	if len(r.Provider) > 0 {
		cfg["provider"] = r.Provider
	}
	return cfg
}

// PlanRoutine compares the deployment's config with what was applied.
func (p *Provider) PlanRoutine(_ context.Context, r *provider.Routine, prior *state.RoutineEntry) (*provider.RoutinePlan, error) {
	s, _ := readSettings(r.Env.Spec, r.Placement)
	cfg := routineConfig(r, s)
	dg, err := digest.Of(cfg)
	if err != nil {
		return nil, err
	}
	pl := provider.DefaultRoutinePlan(r, dg, cfg, prior)
	if pl.Action == provider.Create {
		pl.Notes = append(pl.Notes, "each run starts a session in Environment/"+r.Environment+withVaults(r.Vaults))
	}
	return pl, nil
}

func withVaults(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return ", attaching Vault/" + names[0]
	}
	out := ", attaching vaults"
	for i, n := range names {
		if i > 0 {
			out += ","
		}
		out += " Vault/" + n
	}
	return out
}

// deployment is what a deployment runs: the agent version apply bound, the
// Environment's host object and the vaults.
type deployment struct {
	agentID     string
	version     int64
	environment string
	vaults      []string
}

func runsWith(pl *provider.RoutinePlan) (deployment, error) {
	var d deployment
	if pl.Agent == nil || pl.Agent.Binding.HostID == "" {
		return d, fmt.Errorf("%s: %s isn't applied", pl.ID, pl.Desired.Agent)
	}
	d.agentID = pl.Agent.Binding.HostID
	d.version, _ = strconv.ParseInt(pl.Agent.Binding.Version, 10, 64)
	if pl.Environment == nil || pl.Environment.Binding.HostID == "" {
		return d, fmt.Errorf("%s: Environment/%s isn't applied", pl.ID, pl.Desired.Environment)
	}
	d.environment = pl.Environment.Binding.HostID
	d.vaults = []string{}
	for _, v := range pl.Vaults {
		d.vaults = append(d.vaults, v.Binding.HostID)
	}
	slices.Sort(d.vaults)
	return d, nil
}

func (d deployment) agent() *anthropic.BetaManagedAgentsAgentParams {
	a := &anthropic.BetaManagedAgentsAgentParams{ID: d.agentID}
	if d.version > 0 {
		a.Version = param.NewOpt(d.version)
	}
	return a
}

// taskEvents opens each session with the routine's task as a user message.
func taskEvents(r *provider.Routine) []anthropic.BetaManagedAgentsDeploymentInitialEventParamsUnion {
	return []anthropic.BetaManagedAgentsDeploymentInitialEventParamsUnion{{
		OfUserMessage: &anthropic.BetaManagedAgentsUserMessageEventParams{
			Content: []anthropic.BetaManagedAgentsUserMessageEventParamsContentUnion{{
				OfText: &anthropic.BetaManagedAgentsTextBlockParam{Text: r.Task},
			}},
		},
	}}
}

func schedule(r *provider.Routine) anthropic.BetaManagedAgentsScheduleParams {
	return anthropic.BetaManagedAgentsScheduleParams{Expression: r.Cron, Timezone: r.Timezone}
}

// ApplyRoutine creates the deployment, or updates it in place: its
// schedule, task, agent version, environment and vaults are all replaced.
// A deployment paused on the host stays paused.
func (p *Provider) ApplyRoutine(ctx context.Context, pl *provider.RoutinePlan) (*provider.Applied, error) {
	r := pl.Desired
	s, _ := readSettings(r.Env.Spec, r.Placement)
	d, err := runsWith(pl)
	if err != nil {
		return nil, err
	}
	name := deploymentName(r, s)
	meta := map[string]string{metaLogicalID: r.ID(), metaTarget: r.Env.Target}
	opts := passthrough(r.Provider)
	var dep *anthropic.BetaManagedAgentsDeployment
	if pl.Action == provider.Update {
		id := pl.Prior.Binding.HostID
		p.logf("Updating deployment %s (%s)\n", name, id)
		dep, err = p.client.Beta.Deployments.Update(ctx, id, anthropic.BetaDeploymentUpdateParams{
			Name:          param.NewOpt(name),
			Description:   param.NewOpt(r.Description),
			Agent:         anthropic.BetaDeploymentUpdateParamsAgentUnion{OfBetaManagedAgentsAgents: d.agent()},
			EnvironmentID: param.NewOpt(d.environment),
			VaultIDs:      d.vaults,
			InitialEvents: taskEvents(r),
			Schedule:      schedule(r),
			Metadata:      meta,
		}, opts...)
	} else {
		p.logf("Creating deployment %s\n", name)
		params := anthropic.BetaDeploymentNewParams{
			Name:          name,
			Agent:         anthropic.BetaDeploymentNewParamsAgentUnion{OfBetaManagedAgentsAgents: d.agent()},
			EnvironmentID: d.environment,
			VaultIDs:      d.vaults,
			InitialEvents: taskEvents(r),
			Schedule:      schedule(r),
			Metadata:      meta,
		}
		if r.Description != "" {
			params.Description = param.NewOpt(r.Description)
		}
		dep, err = p.client.Beta.Deployments.New(ctx, params, opts...)
	}
	if err != nil {
		return nil, err
	}
	hash, err := deploymentHash(dep)
	if err != nil {
		return nil, err
	}
	return &provider.Applied{
		Binding:    state.Binding{HostID: dep.ID, Outputs: map[string]string{}},
		RemoteHash: hash,
	}, nil
}

// deploymentHash hashes what Solaria sets on a deployment: its agent
// version, environment, vaults, task and schedule. Pausing a deployment
// doesn't change it: a pause isn't in the Routine, so it isn't drift.
func deploymentHash(d *anthropic.BetaManagedAgentsDeployment) (string, error) {
	events := make([]any, 0, len(d.InitialEvents))
	for _, ev := range d.InitialEvents {
		var v any
		if err := json.Unmarshal([]byte(ev.RawJSON()), &v); err != nil {
			return "", fmt.Errorf("deployment %s: read initial_events: %w", d.ID, err)
		}
		events = append(events, v)
	}
	vaults := slices.Clone(d.VaultIDs)
	slices.Sort(vaults)
	return digest.Of(map[string]any{
		"name":          d.Name,
		"description":   d.Description,
		"agent":         d.Agent.ID + "@" + strconv.FormatInt(d.Agent.Version, 10),
		"environmentId": d.EnvironmentID,
		"vaultIds":      vaults,
		"initialEvents": events,
		"schedule":      d.Schedule.Expression + " " + d.Schedule.Timezone,
	})
}

// ReadRoutine gets the deployment. An archived one counts as gone.
func (p *Provider) ReadRoutine(ctx context.Context, e *state.RoutineEntry) (*provider.Observed, error) {
	dep, err := p.client.Beta.Deployments.Get(ctx, e.Binding.HostID, anthropic.BetaDeploymentGetParams{})
	if isStatus(err, http.StatusNotFound) {
		return &provider.Observed{}, nil
	}
	if err != nil {
		return nil, err
	}
	if !dep.ArchivedAt.IsZero() {
		return &provider.Observed{}, nil
	}
	hash, err := deploymentHash(dep)
	if err != nil {
		return nil, err
	}
	return &provider.Observed{Exists: true, RemoteHash: hash}, nil
}

// DestroyRoutine archives the deployment: the host keeps its past runs
// but schedules no more. One already gone or archived counts as removed.
func (p *Provider) DestroyRoutine(ctx context.Context, e *state.RoutineEntry) error {
	id := e.Binding.HostID
	p.logf("Archiving deployment %s\n", id)
	_, err := p.client.Beta.Deployments.Archive(ctx, id, anthropic.BetaDeploymentArchiveParams{})
	if err == nil || isStatus(err, http.StatusNotFound) || isArchived(err) {
		return nil
	}
	return errors.Join(fmt.Errorf("archive deployment %s", id), err)
}
