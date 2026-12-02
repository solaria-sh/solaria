package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/cron"
	"github.com/solaria-sh/solaria/internal/lockfile"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/providers/container"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/state"
	"github.com/solaria-sh/solaria/internal/validate"
)

func newStatusCommand() *cobra.Command {
	var (
		f      projectFlags
		agent  string
		output string
	)
	cmd := &cobra.Command{
		Use:   "status [-t <target> [-a <agent>]] [path...]",
		Short: "Show what is deployed, and whether it matches the configuration",
		Long: `Status reads the state of one target, or of every target that has
state, and compares each agent's and routine's recorded digest with the
configuration. For each routine it shows the schedule and when it next
fires, worked out from the expression. It doesn't contact any host; run
plan to check for drift.

With -a, it shows one agent and how to start it: the command, how it takes
the task, and the variables it needs. -o json gives the same in a documented
shape, so scripts don't depend on the state format.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if output != "text" && output != "json" {
				return fmt.Errorf("--output must be text or json, not %q", output)
			}
			if agent != "" && f.env == "" {
				return fmt.Errorf("--agent needs --target: an agent's status is per target")
			}
			set, err := loadProject(cmd, args)
			if err != nil {
				return err
			}
			lock, err := lockfile.Read(f.lockFile)
			if err != nil {
				return err
			}
			envs := []string{f.env}
			if f.env == "" {
				if envs, err = targetsWithState(set, f.stateDir); err != nil {
					return err
				}
			}
			res := statusResult{Targets: []envStatus{}}
			for _, env := range envs {
				backend, err := stateBackend(set, env, f.stateDir)
				if err != nil {
					return err
				}
				st, err := backend.Read(env)
				if err != nil {
					return err
				}
				if st == nil {
					st = state.New(env)
				}
				es, err := collectStatus(set, st, lock)
				if err != nil {
					return err
				}
				if agent != "" {
					if es, err = es.only(agent); err != nil {
						return err
					}
				}
				res.Targets = append(res.Targets, es)
			}
			w := cmd.OutOrStdout()
			if output == "json" {
				return encodeJSON(w, res)
			}
			if len(envs) == 0 {
				_, err := fmt.Fprintln(w, "No target has state yet. Run solaria apply -t <target> first.")
				return err
			}
			for i, es := range res.Targets {
				if i > 0 {
					if _, err := fmt.Fprintln(w); err != nil {
						return err
					}
				}
				if err := writeStatus(w, es, f.lockFile, agent != ""); err != nil {
					return err
				}
			}
			return nil
		},
	}
	f.register(cmd, false)
	registerLockFile(cmd, &f.lockFile)
	cmd.Flags().StringVarP(&agent, "agent", "a", "", "show one agent of the target, with how to start it")
	cmd.Flags().StringVarP(&output, "output", "o", "text", "output format: text or json")
	return cmd
}

// statusResult is what status -o json prints. Its shape is documented in
// docs/concepts.md; change it only together with that page.
type statusResult struct {
	Targets []envStatus `json:"targets"`
}

type envStatus struct {
	Name string `json:"name"`
	// Serial is the state's serial; 0 when the target has no state.
	Serial int `json:"serial"`
	// InConfiguration is false for a target that only has state.
	InConfiguration bool `json:"inConfiguration"`
	// Locked means solaria.lock pins the target.
	Locked bool `json:"locked"`
	// Environments are the host objects of the Environments the agents
	// use, for providers that keep them (ADR 0012, ADR 0020).
	Environments []hostStatus `json:"environments,omitempty"`
	// Vaults are host vaults, for providers that keep them (ADR 0016).
	Vaults []hostStatus `json:"vaults,omitempty"`
	Agents []agentState `json:"agents"`
	// Routines are the schedules that run the agents (ADR 0024).
	Routines []routineStatus `json:"routines,omitempty"`
}

// routineStatus is a routine's schedule on its host.
type routineStatus struct {
	LogicalID string `json:"logicalId"`
	Provider  string `json:"provider,omitempty"`
	Placement string `json:"placement,omitempty"`
	HostID    string `json:"hostId,omitempty"`
	// Agent is the logical ID of the agent each run starts.
	Agent string `json:"agent"`
	// Cron and Timezone are the schedule as applied, or as configured
	// when the routine isn't applied.
	Cron      string     `json:"cron"`
	Timezone  string     `json:"timezone"`
	Digest    string     `json:"digest,omitempty"`
	AppliedAt *time.Time `json:"appliedAt,omitempty"`
	// Configuration compares what was applied with the configuration.
	Configuration configStatus `json:"configuration"`
	// LockedDigest is the digest solaria.lock pins the routine to.
	LockedDigest string `json:"lockedDigest,omitempty"`
	// NextRuns are the next times the schedule fires, worked out from the
	// expression; a host may skip a run, for example while paused.
	NextRuns []time.Time `json:"nextRuns,omitempty"`
}

type hostStatus struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	Placement string    `json:"placement"`
	HostID    string    `json:"hostId"`
	Version   string    `json:"version,omitempty"`
	Digest    string    `json:"digest"`
	AppliedAt time.Time `json:"appliedAt"`
	// UsedBy lists the agents an Environment is for, or whose sessions
	// attach a vault.
	UsedBy []string `json:"usedBy,omitempty"`
}

// environmentRef is the host object of the Environment an agent's
// sessions start in.
type environmentRef struct {
	Name   string `json:"name"`
	HostID string `json:"hostId"`
}

// vaultRef is a host vault an agent's sessions attach.
type vaultRef struct {
	Name   string `json:"name"`
	HostID string `json:"hostId"`
}

type agentState struct {
	LogicalID string `json:"logicalId"`
	// Annotations are the agent's metadata.annotations, read from the
	// configuration: they're never applied, so state doesn't hold them.
	Annotations map[string]string `json:"annotations,omitempty"`
	Provider    string            `json:"provider,omitempty"`
	Placement   string            `json:"placement,omitempty"`
	HostID      string            `json:"hostId,omitempty"`
	Version     string            `json:"version,omitempty"`
	// Runtime is what runs the agent loop, at the version applied.
	Runtime        string     `json:"runtime,omitempty"`
	SpecDigest     string     `json:"specDigest,omitempty"`
	ResolvedDigest string     `json:"resolvedDigest,omitempty"`
	AppliedAt      *time.Time `json:"appliedAt,omitempty"`
	// Configuration compares what was applied with the configuration.
	Configuration configStatus `json:"configuration"`
	// LockedDigest is the resolvedDigest solaria.lock pins the agent to.
	LockedDigest string `json:"lockedDigest,omitempty"`
	// Run is the command that starts the agent, ready for a shell.
	Run string `json:"run,omitempty"`
	// Steps is the file with the steps that finish the agent's last apply
	// on its host, for providers that leave some to a person (ADR 0026).
	Steps      string            `json:"steps,omitempty"`
	Invocation *state.Invocation `json:"invocation,omitempty"`
	// Environment is the host object of the agent's Environment, to start
	// sessions in, on hosts that keep one.
	Environment *environmentRef `json:"environment,omitempty"`
	// Vaults are the host vaults to attach when starting a session, on
	// hosts that keep credentials in vaults.
	Vaults []vaultRef `json:"vaults,omitempty"`
}

// configStatus compares an agent's state with the configuration.
type configStatus string

const (
	configUpToDate         configStatus = "upToDate"
	configChanged          configStatus = "changed"
	configOverridesChanged configStatus = "overridesChanged"
	configRemoved          configStatus = "removed"
	configNotApplied       configStatus = "notApplied"
	configNoLongerSelected configStatus = "noLongerSelected"
)

// text is how the status table says it.
func (c configStatus) text() string {
	switch c {
	case configUpToDate:
		return "up to date"
	case configOverridesChanged:
		return "overrides changed"
	case configRemoved:
		return "removed from configuration"
	case configNotApplied:
		return "not applied"
	case configNoLongerSelected:
		return "no longer selected"
	default:
		return string(c)
	}
}

// collectStatus compares a target's state with the configuration
// and the lock file.
func collectStatus(set *config.Set, st *state.State, lock *lockfile.File) (envStatus, error) {
	es := envStatus{
		Name:            st.Target,
		Serial:          st.Serial,
		InConfiguration: set.Lookup(v1alpha1.KindTarget, st.Target) != nil,
		Locked:          lock.Locked(st.Target),
		Agents:          []agentState{},
	}
	desired := map[string]*resolve.Agent{}
	if es.InConfiguration {
		st.AdoptLegacyHost(resolve.DefaultEnvironment(&set.Lookup(v1alpha1.KindTarget, st.Target).Target().Spec))
		agents, err := resolve.Target(set, st.Target)
		if err != nil {
			return es, err
		}
		for i := range agents {
			desired[agents[i].ID()] = &agents[i]
		}
	}
	routines, err := routineStatuses(set, st, lock, es.InConfiguration)
	if err != nil {
		return es, err
	}
	es.Routines = routines
	var pins map[string]lockfile.Entry
	if es.Locked {
		pins = lock.Targets[st.Target].Agents
		for id := range pins {
			if st.Agents[id] == nil && desired[id] == nil {
				desired[id] = nil // listed as locked but not applied
			}
		}
	}
	for _, id := range st.EnvironmentIDs() {
		h := st.Environments[id]
		hs := hostStatus{
			ID: h.ID, Provider: h.Provider, Placement: h.Placement, HostID: h.Binding.HostID,
			Version: h.Binding.Version, Digest: h.Digest, AppliedAt: h.AppliedAt,
		}
		for _, aid := range slices.Sorted(maps.Keys(desired)) {
			if a := desired[aid]; a != nil && v1alpha1.KindEnvironment+"/"+a.Environment == id && st.Agents[aid] != nil {
				hs.UsedBy = append(hs.UsedBy, aid)
			}
		}
		es.Environments = append(es.Environments, hs)
	}

	for _, id := range st.VaultIDs() {
		v := st.Vaults[id]
		vs := hostStatus{
			ID: v.ID, Provider: v.Provider, Placement: v.Placement, HostID: v.Binding.HostID,
			Version: v.Binding.Version, Digest: v.Digest, AppliedAt: v.AppliedAt,
		}
		for _, aid := range st.IDs() {
			if _, ok := st.Agents[aid].Definition.Vaults[strings.TrimPrefix(id, v1alpha1.KindVault+"/")]; ok {
				vs.UsedBy = append(vs.UsedBy, aid)
			}
		}
		es.Vaults = append(es.Vaults, vs)
	}

	ids := st.IDs()
	for id := range desired {
		if st.Agents[id] == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		as := agentState{LogicalID: id}
		if r := set.Lookup(v1alpha1.KindAgent, strings.TrimPrefix(id, v1alpha1.KindAgent+"/")); r != nil {
			as.Annotations = r.Agent().Metadata.Annotations
		}
		if p, ok := pins[id]; ok {
			as.LockedDigest = p.ResolvedDigest
		}
		e, d := st.Agents[id], desired[id]
		if e == nil {
			as.Configuration = configNotApplied
			if d == nil {
				as.Configuration = configNoLongerSelected
			}
			es.Agents = append(es.Agents, as)
			continue
		}
		applied := e.AppliedAt
		as.Provider, as.Placement = e.Provider, e.Placement
		as.HostID, as.Version, as.Runtime = e.Binding.HostID, e.Binding.Version, e.Binding.Runtime
		as.SpecDigest, as.ResolvedDigest = e.SpecDigest, e.ResolvedDigest
		as.AppliedAt = &applied
		as.Configuration = compareConfig(e, d)
		as.Run = e.Binding.Outputs["run"]
		as.Steps = e.Binding.Outputs["steps"]
		as.Invocation = e.Binding.Invocation
		for _, name := range slices.Sorted(maps.Keys(e.Definition.Vaults)) {
			if v := st.Vaults[v1alpha1.KindVault+"/"+name]; v != nil {
				as.Vaults = append(as.Vaults, vaultRef{Name: name, HostID: v.Binding.HostID})
			}
		}
		if d != nil {
			if h := st.Environments[v1alpha1.KindEnvironment+"/"+d.Environment]; h != nil {
				as.Environment = &environmentRef{Name: d.Environment, HostID: h.Binding.HostID}
			}
		}
		es.Agents = append(es.Agents, as)
	}
	return es, nil
}

// only narrows the status to one agent, by name. The agent must be in the
// state or in the configuration.
func (es envStatus) only(name string) (envStatus, error) {
	id := v1alpha1.KindAgent + "/" + name
	for _, as := range es.Agents {
		if as.LogicalID == id {
			es.Environments, es.Vaults, es.Routines = nil, nil, nil
			es.Agents = []agentState{as}
			return es, nil
		}
	}
	return es, fmt.Errorf("agent %q isn't in the state of Target %q, and its configuration doesn't select it", name, es.Name)
}

// routineStatuses lists the routines in the state, and those the target
// lists that aren't applied yet.
func routineStatuses(set *config.Set, st *state.State, lock *lockfile.File, inConfig bool) ([]routineStatus, error) {
	desired := map[string]*resolve.Routine{}
	if inConfig {
		listed, err := resolve.Routines(set, st.Target)
		if err != nil {
			return nil, err
		}
		for i := range listed {
			desired[listed[i].ID()] = &listed[i]
		}
	}
	var pins map[string]lockfile.RoutineEntry
	if lock.Locked(st.Target) {
		pins = lock.Targets[st.Target].Routines
	}
	ids := st.RoutineIDs()
	for id := range desired {
		if st.Routines[id] == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var out []routineStatus
	for _, id := range ids {
		e, d := st.Routines[id], desired[id]
		rs := routineStatus{LogicalID: id, LockedDigest: pins[id].Digest}
		if e == nil {
			rs.Agent, rs.Cron, rs.Timezone = d.Agent, d.Cron, d.Timezone
			rs.Configuration = configNotApplied
		} else {
			applied := e.AppliedAt
			rs.Provider, rs.Placement, rs.HostID = e.Provider, e.Placement, e.Binding.HostID
			rs.Agent, rs.Cron, rs.Timezone = e.Agent, e.Cron, e.Timezone
			rs.Digest, rs.AppliedAt = e.RoutineDigest, &applied
			switch {
			case d == nil:
				rs.Configuration = configRemoved
			case d.Digest == e.RoutineDigest:
				rs.Configuration = configUpToDate
			default:
				rs.Configuration = configChanged
			}
			rs.NextRuns = nextRuns(e.Cron, e.Timezone, statusNow(), 3)
		}
		out = append(out, rs)
	}
	return out, nil
}

// statusNow is the time status works out next runs from.
var statusNow = time.Now

// nextRuns returns up to n times the schedule fires after from, or none
// when the schedule can't be read.
func nextRuns(expr, timezone string, from time.Time, n int) []time.Time {
	s, err := cron.Parse(expr)
	if err != nil {
		return nil
	}
	loc, err := validate.LoadTimezone(timezone)
	if err != nil {
		return nil
	}
	var out []time.Time
	for range n {
		next := s.Next(from, loc)
		if next.IsZero() {
			break
		}
		out = append(out, next)
		from = next
	}
	return out
}

func compareConfig(e *state.Entry, d *resolve.Agent) configStatus {
	switch {
	case d == nil:
		return configRemoved
	case d.ResolvedDigest == e.ResolvedDigest:
		return configUpToDate
	case d.SpecDigest == e.SpecDigest:
		return configOverridesChanged
	default:
		return configChanged
	}
}

// writeStatus prints a target's status as a table. With detail, it
// also prints how to start each agent.
func writeStatus(w io.Writer, es envStatus, lockPath string, detail bool) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Target %s (state serial %d", es.Name, es.Serial)
	if es.Locked {
		fmt.Fprintf(&b, ", locked in %s", lockPath)
	}
	b.WriteString(")\n")
	if !es.InConfiguration {
		b.WriteString("  not in the configuration; solaria destroy -t " + es.Name + " removes what is left\n")
	}
	// Writes to a strings.Builder can't fail.
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	// lockCol is the LOCKED column, present only for a locked target.
	lockCol := func(digest string) string {
		if !es.Locked {
			return ""
		}
		if digest != "" {
			return "\t" + provider.ShortDigest(digest)
		}
		return "\t-"
	}
	header := "  OBJECT\tPROVIDER\tHOST ID\tVERSION\tDIGEST\tAPPLIED\tCONFIGURATION"
	if es.Locked {
		header += "\tLOCKED"
	}
	_, _ = fmt.Fprintln(tw, header)
	for _, h := range es.Environments {
		used := "unused"
		if len(h.UsedBy) > 0 {
			used = "for " + strings.Join(h.UsedBy, ", ")
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s/%s\t%s\t%s\t%s\t%s\t%s%s\n", h.ID, h.Provider, h.Placement, h.HostID,
			orDash(h.Version), provider.ShortDigest(h.Digest), h.AppliedAt.Format("2006-01-02 15:04"), used, lockCol(""))
	}
	for _, v := range es.Vaults {
		used := "unused"
		if len(v.UsedBy) > 0 {
			used = "for " + strings.Join(v.UsedBy, ", ")
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s/%s\t%s\t%s\t%s\t%s\t%s%s\n", v.ID, v.Provider, v.Placement, v.HostID,
			orDash(v.Version), provider.ShortDigest(v.Digest), v.AppliedAt.Format("2006-01-02 15:04"), used, lockCol(""))
	}
	for _, as := range es.Agents {
		if as.AppliedAt == nil {
			_, _ = fmt.Fprintf(tw, "  %s\t-\t-\t-\t-\t-\t%s%s\n", as.LogicalID, as.Configuration.text(), lockCol(as.LockedDigest))
			continue
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s/%s\t%s\t%s\t%s\t%s\t%s%s\n", as.LogicalID, as.Provider, as.Placement, as.HostID,
			orDash(as.Version), provider.ShortDigest(as.ResolvedDigest), as.AppliedAt.Format("2006-01-02 15:04"),
			as.Configuration.text(), lockCol(as.LockedDigest))
	}
	for _, rs := range es.Routines {
		if rs.AppliedAt == nil {
			_, _ = fmt.Fprintf(tw, "  %s\t-\t-\t-\t-\t-\t%s%s\n", rs.LogicalID, rs.Configuration.text(), lockCol(rs.LockedDigest))
			continue
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s/%s\t%s\t-\t%s\t%s\t%s%s\n", rs.LogicalID, rs.Provider, rs.Placement, rs.HostID,
			provider.ShortDigest(rs.Digest), rs.AppliedAt.Format("2006-01-02 15:04"), rs.Configuration.text(), lockCol(rs.LockedDigest))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(es.Routines) > 0 && !detail {
		b.WriteString("\n")
		for _, rs := range es.Routines {
			fmt.Fprintf(&b, "  %s runs %s at %q in %s", rs.LogicalID, rs.Agent, rs.Cron, rs.Timezone)
			if len(rs.NextRuns) > 0 {
				next := make([]string, len(rs.NextRuns))
				for i, t := range rs.NextRuns {
					next[i] = t.Format("2006-01-02 15:04 MST")
				}
				fmt.Fprintf(&b, "; next: %s", strings.Join(next, ", "))
			}
			b.WriteString("\n")
		}
	}
	if detail {
		for _, as := range es.Agents {
			b.WriteString("\n")
			writeInvocation(&b, es.Name, as)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// writeInvocation says what runs an agent and how to start it.
func writeInvocation(b *strings.Builder, env string, as agentState) {
	inv := as.Invocation
	if as.AppliedAt == nil {
		fmt.Fprintf(b, "  Not applied; run solaria apply -t %s first.\n", env)
		return
	}
	if as.Runtime != "" {
		fmt.Fprintf(b, "  runtime: %s\n", as.Runtime)
	}
	if as.Steps != "" {
		fmt.Fprintf(b, "  steps: %s, to finish the last apply on the host; Solaria can't tell whether they're done\n", as.Steps)
	}
	if as.Run == "" && inv == nil {
		fmt.Fprintf(b, "  %s runs the agent on its host; there's no command to start it.\n", as.Provider)
		if e := as.Environment; e != nil {
			fmt.Fprintf(b, "  environment: start sessions in %s (Environment %s)\n", e.HostID, e.Name)
		}
		if len(as.Vaults) > 0 {
			refs := make([]string, len(as.Vaults))
			for i, v := range as.Vaults {
				refs[i] = fmt.Sprintf("%s (%s)", v.HostID, v.Name)
			}
			fmt.Fprintf(b, "  vaults: attach %s when starting a session\n", strings.Join(refs, ", "))
		}
		return
	}
	run := as.Run
	if run == "" {
		run = container.ShellCommand(inv.Argv)
	}
	fmt.Fprintf(b, "  run: %s\n", run)
	if inv == nil {
		b.WriteString("  Applied before Solaria recorded what the command needs; apply again to see it.\n")
		return
	}
	var task []string
	if inv.Task.Flag != "" {
		task = append(task, "after the command with "+inv.Task.Flag)
	}
	if inv.Task.Stdin {
		task = append(task, "on stdin")
	}
	if len(task) > 0 {
		fmt.Fprintf(b, "  task: %s\n", strings.Join(task, ", or "))
	}
	ws := ""
	switch inv.Workspace {
	case state.WorkspaceCwd:
		ws = "the directory it runs in"
	case state.WorkspaceMount:
		ws = "the directory it runs in, mounted into the container"
	case state.WorkspaceBound:
		ws = inv.WorkspacePath + ", wherever it runs"
	}
	if ws != "" {
		if inv.WorkspaceAccess == string(v1alpha1.AccessReadOnly) {
			ws += " (read-only)"
		}
		fmt.Fprintf(b, "  workspace: %s\n", ws)
	}
	if len(inv.Env) > 0 {
		fmt.Fprintf(b, "  environment: %s\n", strings.Join(inv.Env, ", "))
	}
	if inv.EnvFile != "" {
		fmt.Fprintf(b, "  secrets from: %s\n", inv.EnvFile)
	}
	if inv.Result != "" {
		fmt.Fprintf(b, "  prints: %s\n", inv.Result)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
