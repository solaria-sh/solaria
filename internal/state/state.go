// Package state records what Solaria deployed where (ADR 0009): one state
// per target, holding each agent's digests, host binding and history.
// State never holds secret values, only reference names.
package state

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/solaria-sh/solaria/internal/resolve"
)

// Format names the shape of a state file. v2 renamed environment to
// target, and keeps one host object per Environment under environments
// instead of a single host (ADR 0020).
const Format = "solaria.sh/state/v2"

// formatV1 is the state format before ADR 0020: the target's name under
// environment, and its host object under host. decode reads it, and the
// next write stores it as v2.
const formatV1 = "solaria.sh/state/v1"

// State is one target's state.
type State struct {
	Format string `json:"format"`
	// Lineage is fixed when the state is created. A write with another
	// lineage is refused: it belongs to a different state.
	Lineage string `json:"lineage"`
	// Serial increases with every write. A write based on an older serial
	// is refused, so a stale copy can't overwrite newer state.
	Serial int    `json:"serial"`
	Target string `json:"target"`
	// Environments are host objects by logical ID, such as
	// Environment/base, for providers whose host keeps one for each
	// Environment the target's agents share (ADR 0012, ADR 0020).
	Environments map[string]*EnvironmentEntry `json:"environments,omitempty"`
	// Agents by logical ID, such as Agent/reviewer.
	Agents map[string]*Entry `json:"agents"`
	// Vaults are host vaults by logical ID, such as Vault/tracker, for
	// providers whose host keeps credentials in vaults (ADR 0016). Their
	// config names credentials and secrets, never values.
	Vaults map[string]*VaultEntry `json:"vaults,omitempty"`
	// Routines are the host's schedules by logical ID, such as
	// Routine/triage, for providers whose host schedules agent runs (ADR
	// 0024).
	Routines map[string]*RoutineEntry `json:"routines,omitempty"`

	// legacyHost is the ID the single host object of state written before
	// ADR 0020 is kept under, until the engine knows which Environment it
	// belongs to.
	legacyHost string
}

// VaultEntry is a host vault. It has the same shape as an Environment's
// host object: both are host objects the target's agents share.
type VaultEntry = EnvironmentEntry

// RoutineEntry is the host object of a Routine, such as a Managed
// Agents deployment, with the schedule and digest it was applied at.
type RoutineEntry struct {
	// EnvironmentEntry holds the host object, as for an Environment. Its
	// Digest is the provider's digest of the applied config.
	EnvironmentEntry
	// RoutineDigest is the routine's own digest (ADR 0024), the one the
	// lock file pins.
	RoutineDigest string `json:"routineDigest"`
	// Agent is the logical ID of the agent each run starts.
	Agent string `json:"agent"`
	// Cron and Timezone are the schedule applied.
	Cron     string `json:"cron"`
	Timezone string `json:"timezone"`
}

// EnvironmentEntry is an Environment's host object, such as a Managed
// Agents environment.
type EnvironmentEntry struct {
	ID              string `json:"id"`
	Provider        string `json:"provider"`
	ProviderVersion string `json:"providerVersion"`
	Placement       string `json:"placement"`
	// Digest identifies the applied config, as the provider computes it.
	Digest string `json:"digest"`
	// Config is the applied config in the provider's own terms, for
	// showing what a plan changes. It never holds secret values.
	Config     map[string]any `json:"config,omitempty"`
	Binding    Binding        `json:"binding"`
	RemoteHash string         `json:"remoteHash,omitempty"`
	Source     Source         `json:"source"`
	AppliedAt  time.Time      `json:"appliedAt"`
	AppliedBy  string         `json:"appliedBy,omitempty"`
}

// New returns an empty state for a target, with a fresh lineage.
func New(target string) *State {
	return &State{Format: Format, Lineage: newUUID(), Target: target, Agents: map[string]*Entry{}}
}

// IDs returns the logical IDs in the state, sorted.
func (s *State) IDs() []string {
	ids := make([]string, 0, len(s.Agents))
	for id := range s.Agents {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// EnvironmentIDs returns the logical IDs of the state's Environment host
// objects, sorted.
func (s *State) EnvironmentIDs() []string {
	ids := make([]string, 0, len(s.Environments))
	for id := range s.Environments {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// AdoptLegacyHost files the host object of state written before ADR 0020
// under the Environment it now belongs to: the target's default
// Environment, or its only one. Planning calls it once it knows which.
// It does nothing for other state, or when that Environment already has
// an entry.
func (s *State) AdoptLegacyHost(environment string) {
	id := s.legacyHost
	if id == "" {
		return
	}
	s.legacyHost = ""
	to := "Environment/" + environment
	if id == to {
		return
	}
	if _, taken := s.Environments[to]; taken {
		return
	}
	e := s.Environments[id]
	delete(s.Environments, id)
	e.ID = to
	s.Environments[to] = e
}

// VaultIDs returns the logical IDs of the state's vaults, sorted.
func (s *State) VaultIDs() []string {
	ids := make([]string, 0, len(s.Vaults))
	for id := range s.Vaults {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// RoutineIDs returns the logical IDs of the state's routines, sorted.
func (s *State) RoutineIDs() []string {
	ids := make([]string, 0, len(s.Routines))
	for id := range s.Routines {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Entry is one deployed agent.
type Entry struct {
	ID              string `json:"id"`
	Provider        string `json:"provider"`
	ProviderVersion string `json:"providerVersion"`
	Placement       string `json:"placement"`
	SpecDigest      string `json:"specDigest"`
	ResolvedDigest  string `json:"resolvedDigest"`
	// Binding is what the host calls the deployed agent.
	Binding Binding `json:"binding"`
	// RemoteHash is a hash of the host object as of the last apply. A
	// refresh that finds another hash reports drift.
	RemoteHash string `json:"remoteHash,omitempty"`
	// Definition is what was applied, for showing what a plan changes.
	Definition resolve.Definition `json:"definition"`
	Source     Source             `json:"source"`
	AppliedAt  time.Time          `json:"appliedAt"`
	AppliedBy  string             `json:"appliedBy,omitempty"`
	// History holds earlier bindings, oldest first.
	History []Revision `json:"history,omitempty"`
}

// Binding identifies the host object.
type Binding struct {
	HostID  string            `json:"hostId"`
	Version string            `json:"version,omitempty"`
	Outputs map[string]string `json:"outputs,omitempty"`
	// Runtime is what runs the agent loop, at the version the provider
	// installed or targeted, such as gitagent@<commit>. A model's results
	// depend on its harness, so evals need it. Providers that don't pin
	// one, and entries applied before Solaria recorded it, have none.
	Runtime string `json:"runtime,omitempty"`
	// Invocation is how to start the agent, for providers whose agents run
	// where the caller starts them. Hosts that run agents themselves, and
	// entries applied before Solaria recorded it, have none.
	Invocation *Invocation `json:"invocation,omitempty"`
}

// WorkspacePlaceholder stands, in an Invocation's Argv, for the absolute
// path of the folder the agent works on.
const WorkspacePlaceholder = "{workspace}"

// Invocation is how a caller starts an agent: a command, what it needs from
// the caller, and what it prints. It names secrets but never holds their
// values.
type Invocation struct {
	// Argv is the command and its arguments, without the task. An argument
	// may contain WorkspacePlaceholder.
	Argv []string `json:"argv"`
	// Workspace says how the agent finds the folder it works on: "cwd" when
	// the command runs in it, "mount" when Argv mounts it through
	// WorkspacePlaceholder, "path" when the target binds a folder,
	// WorkspacePath, which the command works on wherever it starts.
	Workspace string `json:"workspace"`
	// WorkspacePath is the folder the target binds as the workspace.
	WorkspacePath string `json:"workspacePath,omitempty"`
	// WorkspaceAccess is read-only or read-write: what the agent may do to
	// its workspace, which the host enforces.
	WorkspaceAccess string `json:"workspaceAccess,omitempty"`
	// Task is how the command takes the task.
	Task TaskInput `json:"task"`
	// Env names the variables the command reads from the caller's
	// environment.
	Env []string `json:"env,omitempty"`
	// EnvFile is the dotenv file the command reads secrets from.
	EnvFile string `json:"envFile,omitempty"`
	// SignIns lists the MCP OAuth access tokens the command reads from the
	// caller's environment, which the caller sets with solaria mcp token
	// (ADR 0025). Env lists their variables too.
	SignIns []SignInToken `json:"signIns,omitempty"`
	// Result names the format of what the command prints on stdout, when
	// it's a format Solaria defines.
	Result string `json:"result,omitempty"`
}

// SignInToken is a variable a run reads an MCP OAuth access token from.
type SignInToken struct {
	// Env is the variable.
	Env string `json:"env"`
	// Server is the McpServer's name.
	Server string `json:"server"`
	// URL is the remote's URL, which the target's sign-in is kept under.
	URL string `json:"url"`
}

// How an Invocation finds its workspace.
const (
	WorkspaceCwd   = "cwd"
	WorkspaceMount = "mount"
	WorkspaceBound = "path"
)

// TaskInput is how a command takes its task.
type TaskInput struct {
	// Flag precedes the task as an argument, such as -p.
	Flag string `json:"flag,omitempty"`
	// Stdin means the command also reads the task from stdin when no flag
	// is given.
	Stdin bool `json:"stdin"`
}

// Source is the commit an apply was made from.
type Source struct {
	Commit string `json:"commit,omitempty"`
	// Dirty means the worktree had uncommitted changes, so Commit alone
	// doesn't reproduce what was applied.
	Dirty bool `json:"dirty,omitempty"`
}

// Revision is an earlier binding of an entry.
type Revision struct {
	SpecDigest     string    `json:"specDigest"`
	ResolvedDigest string    `json:"resolvedDigest"`
	Binding        Binding   `json:"binding"`
	Source         Source    `json:"source"`
	AppliedAt      time.Time `json:"appliedAt"`
}

// Revision returns the entry's current binding as a history item.
func (e *Entry) Revision() Revision {
	return Revision{
		SpecDigest:     e.SpecDigest,
		ResolvedDigest: e.ResolvedDigest,
		Binding:        e.Binding,
		Source:         e.Source,
		AppliedAt:      e.AppliedAt,
	}
}

// ErrStale means a write was based on an outdated or foreign state.
var ErrStale = errors.New("state changed since it was read")

// checkWrite refuses to write s over current (nil when there is no state)
// unless s was read from it: same lineage and serial. where says where
// current is kept, such as "on disk".
func checkWrite(current, s *State, where string) error {
	if current != nil {
		if current.Lineage != s.Lineage {
			return fmt.Errorf("%w: lineage %s %s, %s in this run (another state was put in its place)", ErrStale, current.Lineage, where, s.Lineage)
		}
		if current.Serial != s.Serial {
			return fmt.Errorf("%w: serial %d %s, this run read %d", ErrStale, current.Serial, where, s.Serial)
		}
	} else if s.Serial != 0 {
		return fmt.Errorf("%w: the state was removed after serial %d", ErrStale, s.Serial)
	}
	return nil
}

// decode parses a state read from where, a path or URL for messages.
func decode(b []byte, where string) (*State, error) {
	var s struct {
		State
		// Environment is where v1 kept the target's name.
		Environment string `json:"environment"`
		// Host is where state before ADR 0020 kept the target's single
		// host object.
		Host *EnvironmentEntry `json:"host"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("read state %s: %w", where, err)
	}
	if s.Format == formatV1 {
		s.Format, s.Target = Format, s.Environment
	}
	if s.Format != Format {
		return nil, fmt.Errorf("state %s has format %q; this version of solaria reads %s", where, s.Format, Format)
	}
	if s.Agents == nil {
		s.Agents = map[string]*Entry{}
	}
	if h := s.Host; h != nil {
		// Keep it under its old ID, Environment/<target>, until planning
		// knows which Environment it belongs to (AdoptLegacyHost).
		if s.Environments == nil {
			s.Environments = map[string]*EnvironmentEntry{}
		}
		if _, taken := s.Environments[h.ID]; !taken {
			s.Environments[h.ID] = h
			s.legacyHost = h.ID
		}
	}
	return &s.State, nil
}

// LockedError means another process holds a target's lock.
type LockedError struct {
	Target string
	Holder LockInfo
}

func (e *LockedError) Error() string {
	h := e.Holder
	return fmt.Sprintf("target %q is locked by %s (%s, since %s, lock %s); if no one is using it, run: solaria force-unlock -t %s %s",
		e.Target, h.Who, h.Operation, h.Created.Format(time.RFC3339), h.Nonce, e.Target, h.Nonce)
}

// LockInfo describes who holds a lock.
type LockInfo struct {
	Nonce     string    `json:"nonce"`
	Operation string    `json:"operation"`
	Who       string    `json:"who"`
	Created   time.Time `json:"created"`
}

// Backend stores states: Local in a directory, AzureBlob in an Azure
// Storage container (ADR 0009).
type Backend interface {
	// Lock takes the target's lock and returns its nonce.
	Lock(env string, info LockInfo) (nonce string, err error)
	// Unlock releases a lock this process holds.
	Unlock(env, nonce string) error
	// ForceUnlock releases a lock whatever holds it, if the nonce matches.
	ForceUnlock(env, nonce string) error
	// Read returns the target's state, or nil if it has none.
	Read(env string) (*State, error)
	// Write stores s, which must have been read (or created) from the
	// current state: same lineage and serial. It increments s.Serial.
	Write(s *State) error
	// Targets lists the targets that have state, sorted.
	Targets() ([]string, error)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// NewNonce returns a random lock nonce.
func NewNonce() string { return newUUID() }
