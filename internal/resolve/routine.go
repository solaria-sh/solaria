package resolve

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/digest"
)

// RoutineFormat names the shape a routine's digest is computed over (ADR
// 0024). Change it whenever that shape changes.
const RoutineFormat = "solaria.sh/routine/v1"

// Routine is a Routine as one target runs it: the task read from its file,
// and only the provider fields for the target's provider.
type Routine struct {
	Name string
	// Agent is the logical ID of the agent each run starts.
	Agent string
	// Digest covers the fields below, never the routine's file path.
	Digest string
	RoutineDefinition
}

// RoutineDefinition is what a routine's digest is computed over.
type RoutineDefinition struct {
	Format      string `json:"format"`
	Description string `json:"description,omitempty"`
	// Agent is the agent's name.
	Agent    string `json:"agent"`
	Cron     string `json:"cron"`
	Timezone string `json:"timezone"`
	// Task is the message that starts each run, with CRLF line endings
	// turned into LF.
	Task string `json:"task"`
	// Provider holds the routine's fields for the target's provider.
	Provider map[string]any `json:"provider,omitempty"`
}

// ID returns the routine's logical ID, such as Routine/triage.
func (r *Routine) ID() string { return v1alpha1.KindRoutine + "/" + r.Name }

// Routines resolves the routines the named target lists, sorted by name.
func Routines(set *config.Set, target string) ([]Routine, error) {
	tr := set.Lookup(v1alpha1.KindTarget, target)
	if tr == nil {
		return nil, fmt.Errorf("no Target named %q", target)
	}
	spec := tr.Target().Spec
	var out []Routine
	for _, ref := range spec.Routines {
		r := set.Lookup(v1alpha1.KindRoutine, ref.Ref)
		if r == nil {
			return nil, fmt.Errorf("Target %q: no Routine named %q", target, ref.Ref)
		}
		rt, err := routine(r, spec.Provider)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", r.ID(), err)
		}
		out = append(out, rt)
	}
	slices.SortFunc(out, func(a, b Routine) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func routine(r *config.Resource, provider string) (Routine, error) {
	spec := r.Routine().Spec
	d := RoutineDefinition{
		Format:      RoutineFormat,
		Description: spec.Description,
		Agent:       spec.Agent.Ref,
		Cron:        spec.Schedule.Cron,
		Timezone:    spec.Schedule.Timezone,
		Task:        string(normalizeText([]byte(spec.Task.Text))),
		Provider:    spec.Providers[provider],
	}
	if spec.Task.File != "" {
		b, err := ReadText(filepath.Join(r.Dir(), filepath.FromSlash(spec.Task.File)))
		if err != nil {
			return Routine{}, fmt.Errorf("task.file: %w", err)
		}
		d.Task = string(b)
	}
	dg, err := digest.Of(d)
	if err != nil {
		return Routine{}, err
	}
	return Routine{Name: r.Name, Agent: v1alpha1.KindAgent + "/" + spec.Agent.Ref, Digest: dg, RoutineDefinition: d}, nil
}
