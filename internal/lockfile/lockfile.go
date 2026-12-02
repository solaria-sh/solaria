// Package lockfile reads, writes and checks solaria.lock, the committed file
// that pins the digests each target may run (ADR 0013).
package lockfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/diag"
	"github.com/solaria-sh/solaria/internal/resolve"
)

// Format identifies this version of the lock file format. v2 renamed
// environments to targets (ADR 0020).
const Format = "solaria.sh/lock/v2"

// formatV1 is the format before ADR 0020: the same shape, with targets
// under environments. Read accepts it, and the next write stores v2.
const formatV1 = "solaria.sh/lock/v1"

// DefaultPath is where the lock file lives, relative to the working
// directory.
const DefaultPath = "solaria.lock"

// File is the lock file. Its JSON form is fixed: Write always produces the
// same bytes for the same content.
type File struct {
	Format string `json:"format"`
	// DefinitionFormat is resolve.Format when the file was written. Digests
	// from another format can't be compared.
	DefinitionFormat string             `json:"definitionFormat"`
	Targets          map[string]*Target `json:"targets"`
}

// Target holds the pinned agents and routines of one target.
type Target struct {
	// Agents is keyed by logical ID (Agent/<name>).
	Agents map[string]Entry `json:"agents"`
	// Routines is keyed by logical ID (Routine/<name>), ADR 0024.
	Routines map[string]RoutineEntry `json:"routines,omitempty"`
}

// RoutineEntry pins one routine.
type RoutineEntry struct {
	Digest string `json:"digest"`
	// Commit is as in Entry.
	Commit string `json:"commit,omitempty"`
}

// Entry pins one agent.
type Entry struct {
	SpecDigest     string `json:"specDigest"`
	ResolvedDigest string `json:"resolvedDigest"`
	// Commit is the source commit the digests were computed from. It is
	// empty when the worktree had uncommitted changes.
	Commit string `json:"commit,omitempty"`
}

// New returns an empty lock file in the current formats.
func New() *File {
	return &File{Format: Format, DefinitionFormat: resolve.Format, Targets: map[string]*Target{}}
}

var (
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

// Read reads the lock file at path. A missing file is not an error: it
// returns nil, and no target is locked.
func Read(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read lock file: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var raw struct {
		File
		// Environments is where v1 kept the targets.
		Environments map[string]*Target `json:"environments"`
	}
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%s: not a valid lock file: %w", path, err)
	}
	f := raw.File
	switch {
	case f.Format == formatV1 && f.Targets != nil:
		return nil, fmt.Errorf("%s: format %s keeps targets under environments, not targets", path, formatV1)
	case f.Format == formatV1:
		f.Format, f.Targets = Format, raw.Environments
	case raw.Environments != nil:
		return nil, fmt.Errorf("%s: format %s keeps targets under targets; environments is the v1 name", path, Format)
	}
	if err := f.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Targets == nil {
		f.Targets = map[string]*Target{}
	}
	return &f, nil
}

func (f *File) check() error {
	if f.Format != Format {
		return fmt.Errorf("format is %q; this Solaria reads %q", f.Format, Format)
	}
	if f.DefinitionFormat == "" {
		return errors.New("definitionFormat is missing")
	}
	for env, e := range f.Targets {
		if e == nil {
			return fmt.Errorf("targets.%s is null", env)
		}
		for id, a := range e.Agents {
			name, ok := strings.CutPrefix(id, v1alpha1.KindAgent+"/")
			if !ok || name == "" {
				return fmt.Errorf("targets.%s.agents: %q is not a logical ID like Agent/<name>", env, id)
			}
			if !digestRE.MatchString(a.SpecDigest) || !digestRE.MatchString(a.ResolvedDigest) {
				return fmt.Errorf("targets.%s.agents.%s: specDigest and resolvedDigest must be sha256:<64 hex digits>", env, id)
			}
			if a.Commit != "" && !commitRE.MatchString(a.Commit) {
				return fmt.Errorf("targets.%s.agents.%s: commit %q is not a full commit hash", env, id, a.Commit)
			}
		}
		for id, r := range e.Routines {
			name, ok := strings.CutPrefix(id, v1alpha1.KindRoutine+"/")
			if !ok || name == "" {
				return fmt.Errorf("targets.%s.routines: %q is not a logical ID like Routine/<name>", env, id)
			}
			if !digestRE.MatchString(r.Digest) {
				return fmt.Errorf("targets.%s.routines.%s: digest must be sha256:<64 hex digits>", env, id)
			}
			if r.Commit != "" && !commitRE.MatchString(r.Commit) {
				return fmt.Errorf("targets.%s.routines.%s: commit %q is not a full commit hash", env, id, r.Commit)
			}
		}
	}
	return nil
}

// Write writes the file to path, replacing it atomically.
func Write(path string, f *File) error {
	if f.Targets == nil {
		f.Targets = map[string]*Target{}
	}
	for _, e := range f.Targets {
		if e.Agents == nil {
			e.Agents = map[string]Entry{}
		}
	}
	// encoding/json writes map keys sorted, and struct fields in order.
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("write lock file: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".solaria.lock-*")
	if err != nil {
		return fmt.Errorf("write lock file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write lock file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write lock file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write lock file: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write lock file: %w", err)
	}
	return nil
}

// Locked reports whether env is pinned.
func (f *File) Locked(env string) bool {
	return f != nil && f.Targets[env] != nil
}

// Validate checks the file against the configuration: every target it
// pins must exist.
func (f *File) Validate(path string, set *config.Set) diag.List {
	if f == nil {
		return nil
	}
	var diags diag.List
	for _, env := range sortedKeys(f.Targets) {
		if set.Lookup(v1alpha1.KindTarget, env) == nil {
			diags = append(diags, diag.Errorf(path, diag.Pos{},
				"locks Target %q, which isn't in the configuration; run %s to unpin it",
				env, Command(path, env, "--remove")))
		}
	}
	return diags
}

// Check compares the agents and routines a target resolves to with its
// pins. It returns nothing for a target that isn't locked.
func (f *File) Check(path, env string, agents []resolve.Agent, routines []resolve.Routine) diag.List {
	if !f.Locked(env) {
		return nil
	}
	if f.DefinitionFormat != resolve.Format {
		return diag.List{diag.Errorf(path, diag.Pos{},
			"written for definition format %s, but this Solaria computes digests in %s, so every digest has changed; run %s for each target in it",
			f.DefinitionFormat, resolve.Format, Command(path, "<target>"))}
	}
	pins := f.Targets[env].Agents
	var diags diag.List
	selected := map[string]bool{}
	for i := range agents {
		a := &agents[i]
		selected[a.ID()] = true
		pin, ok := pins[a.ID()]
		switch {
		case !ok:
			diags = append(diags, diag.Errorf(path, diag.Pos{},
				"Target %q selects %s, which the lock doesn't list yet (resolvedDigest %s); run %s to promote it",
				env, a.ID(), a.ResolvedDigest, Command(path, env, "-a", a.Name)))
		case pin.ResolvedDigest != a.ResolvedDigest:
			diags = append(diags, diag.Errorf(path, diag.Pos{},
				"Target %q is locked to %s at resolvedDigest %s, but the configuration resolves to %s; run %s to promote it",
				env, a.ID(), pin.ResolvedDigest, a.ResolvedDigest, Command(path, env, "-a", a.Name)))
		}
	}
	for _, id := range sortedKeys(pins) {
		if selected[id] {
			continue
		}
		name := strings.TrimPrefix(id, v1alpha1.KindAgent+"/")
		diags = append(diags, diag.Errorf(path, diag.Pos{},
			"Target %q is locked with %s, which it no longer selects; run %s to promote its removal",
			env, id, Command(path, env, "-a", name)))
	}
	return append(diags, f.checkRoutines(path, env, routines)...)
}

func (f *File) checkRoutines(path, env string, routines []resolve.Routine) diag.List {
	pins := f.Targets[env].Routines
	var diags diag.List
	listed := map[string]bool{}
	for i := range routines {
		r := &routines[i]
		listed[r.ID()] = true
		pin, ok := pins[r.ID()]
		switch {
		case !ok:
			diags = append(diags, diag.Errorf(path, diag.Pos{},
				"Target %q lists %s, which the lock doesn't list yet (digest %s); run %s to promote it",
				env, r.ID(), r.Digest, Command(path, env, "-r", r.Name)))
		case pin.Digest != r.Digest:
			diags = append(diags, diag.Errorf(path, diag.Pos{},
				"Target %q is locked to %s at digest %s, but the configuration resolves to %s; run %s to promote it",
				env, r.ID(), pin.Digest, r.Digest, Command(path, env, "-r", r.Name)))
		}
	}
	for _, id := range sortedKeys(pins) {
		if listed[id] {
			continue
		}
		name := strings.TrimPrefix(id, v1alpha1.KindRoutine+"/")
		diags = append(diags, diag.Errorf(path, diag.Pos{},
			"Target %q is locked with %s, which it no longer lists; run %s to promote its removal",
			env, id, Command(path, env, "-r", name)))
	}
	return diags
}

// Command returns the solaria lock command for env with extra arguments,
// naming the lock file when it isn't the default.
func Command(path, env string, args ...string) string {
	parts := []string{"solaria", "lock", "-t", env}
	parts = append(parts, args...)
	if filepath.Clean(path) != DefaultPath {
		parts = append(parts, "--lock-file", path)
	}
	return strings.Join(parts, " ")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Change is one pin that Lock added, moved or removed. Old is "" for an
// added pin, New for a removed one. Both are the digest the pin shows: an
// agent's resolvedDigest, or a routine's digest.
type Change struct {
	ID       string
	Old, New string
}

// Selection names what Lock updates. When both lists are empty, it updates
// the whole target.
type Selection struct {
	Agents, Routines []string
}

// Lock pins env's agents and routines to their current digests. With an
// empty selection, it pins every agent the target selects and every
// routine it lists, and drops the others. Otherwise it updates only those
// named: one the target still has is pinned, and one it no longer has is
// unpinned. A pin whose digests haven't changed is kept as it is, commit
// included, so moving HEAD alone changes nothing. It returns the changes,
// sorted by logical ID.
func (f *File) Lock(env string, agents []resolve.Agent, routines []resolve.Routine, sel Selection, commit string) ([]Change, error) {
	e := f.Targets[env]
	if e == nil {
		e = &Target{}
	}
	if e.Agents == nil {
		e.Agents = map[string]Entry{}
	}
	all := len(sel.Agents) == 0 && len(sel.Routines) == 0

	agentPins := map[string]Entry{}
	for i := range agents {
		a := &agents[i]
		agentPins[a.Name] = Entry{SpecDigest: a.SpecDigest, ResolvedDigest: a.ResolvedDigest, Commit: commit}
	}
	changes, err := lockKind(env, v1alpha1.KindAgent, e.Agents, agentPins, sel.Agents, all,
		func(a, b Entry) bool { return a.SpecDigest == b.SpecDigest && a.ResolvedDigest == b.ResolvedDigest },
		func(p Entry) string { return p.ResolvedDigest })
	if err != nil {
		return nil, err
	}

	if e.Routines == nil {
		e.Routines = map[string]RoutineEntry{}
	}
	routinePins := map[string]RoutineEntry{}
	for i := range routines {
		routinePins[routines[i].Name] = RoutineEntry{Digest: routines[i].Digest, Commit: commit}
	}
	rc, err := lockKind(env, v1alpha1.KindRoutine, e.Routines, routinePins, sel.Routines, all,
		func(a, b RoutineEntry) bool { return a.Digest == b.Digest },
		func(p RoutineEntry) string { return p.Digest })
	if err != nil {
		return nil, err
	}
	changes = append(changes, rc...)
	if len(e.Routines) == 0 {
		e.Routines = nil
	}

	f.Targets[env] = e
	f.DefinitionFormat = resolve.Format
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.ID, b.ID) })
	return changes, nil
}

// lockKind updates the pins of one kind. current holds the pins the
// configuration resolves to, by name; names are those to update, or every
// one when all is set.
func lockKind[P any](env, kind string, pins map[string]P, current map[string]P, names []string, all bool, same func(a, b P) bool, shown func(P) string) ([]Change, error) {
	if all {
		names = slices.Collect(maps.Keys(current))
		for id := range pins {
			name := strings.TrimPrefix(id, kind+"/")
			if _, ok := current[name]; !ok {
				names = append(names, name)
			}
		}
	}
	has := "select an Agent"
	if kind == v1alpha1.KindRoutine {
		has = "list a Routine"
	}
	for _, n := range names {
		if _, ok := current[n]; ok {
			continue
		}
		if _, ok := pins[kind+"/"+n]; !ok {
			return nil, fmt.Errorf("Target %q doesn't %s named %q, and the lock doesn't list one", env, has, n)
		}
	}
	var changes []Change
	for _, n := range names {
		id := kind + "/" + n
		old, had := pins[id]
		pin, ok := current[n]
		switch {
		case !ok:
			delete(pins, id)
			changes = append(changes, Change{ID: id, Old: shown(old)})
		case had && same(old, pin):
		default:
			pins[id] = pin
			c := Change{ID: id, New: shown(pin)}
			if had {
				c.Old = shown(old)
			}
			changes = append(changes, c)
		}
	}
	return changes, nil
}

// Stale returns the targets, other than env, whose pins were written
// in another definition format and so need locking again.
func (f *File) Stale(oldFormat, env string) []string {
	if oldFormat == resolve.Format {
		return nil
	}
	var out []string
	for _, name := range sortedKeys(f.Targets) {
		if name != env {
			out = append(out, name)
		}
	}
	return out
}
