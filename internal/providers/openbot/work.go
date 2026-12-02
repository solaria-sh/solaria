package openbot

import (
	"reflect"
	"slices"
	"strings"

	"github.com/solaria-sh/solaria/internal/resolve"
)

// work is what a person does in OpenBot for one agent. For a new agent the
// import carries the description, title and skills, so only what it can't
// carry is listed; for an existing one, every change is.
type work struct {
	agent  string
	create bool
	// instructions is set when the person pastes them.
	instructions bool
	// model is set when the person chooses it: provider:model.
	model, effort string
	// description and title are set when they change on an existing agent.
	description, title *string
	// skills changed or added on an existing agent, and skills removed.
	skills, skillsRemoved []string
	// grant and revoke are MCP servers the agent starts or stops using;
	// edit are servers it keeps whose definition changed.
	grant, revoke, edit []string
}

// agentWork compares desired with what OpenBot has: prior, or nothing.
func agentWork(a *resolve.Agent, prior *resolve.Definition) *work {
	d := a.Definition
	w := &work{agent: a.Name, create: prior == nil}
	if prior == nil {
		w.instructions = instructions(d) != ""
		w.model, w.effort = d.Model.Preferred, string(d.Model.Effort)
		w.grant = sortedKeys(d.Tools.MCP)
		return w
	}
	w.instructions = instructions(d) != instructions(*prior)
	if d.Model.Preferred != prior.Model.Preferred || d.Model.Effort != prior.Model.Effort {
		w.model, w.effort = d.Model.Preferred, string(d.Model.Effort)
	}
	if d.Description != prior.Description {
		w.description = &d.Description
	}
	if t := title(d); t != title(*prior) {
		w.title = &t
	}
	for _, s := range sortedKeys(d.Skills) {
		if old, ok := prior.Skills[s]; !ok || !reflect.DeepEqual(old, d.Skills[s]) {
			w.skills = append(w.skills, s)
		}
	}
	for _, s := range sortedKeys(prior.Skills) {
		if _, ok := d.Skills[s]; !ok {
			w.skillsRemoved = append(w.skillsRemoved, s)
		}
	}
	for _, s := range sortedKeys(d.Tools.MCP) {
		old, ok := prior.Tools.MCP[s]
		switch {
		case !ok:
			w.grant = append(w.grant, s)
		case !reflect.DeepEqual(old.Spec, d.Tools.MCP[s].Spec):
			w.edit = append(w.edit, s)
		}
	}
	for _, s := range sortedKeys(prior.Tools.MCP) {
		if _, ok := d.Tools.MCP[s]; !ok {
			w.revoke = append(w.revoke, s)
		}
	}
	return w
}

// hasSteps says whether the person has anything to do.
func (w *work) hasSteps() bool { return len(w.summary()) > 0 }

// summary lists the tasks in a few words each, for plan notes.
func (w *work) summary() []string {
	var out []string
	if w.create {
		out = append(out, "import it")
	}
	if w.instructions {
		out = append(out, "paste its instructions")
	}
	if w.model != "" {
		out = append(out, "choose its model")
	}
	if w.description != nil {
		out = append(out, "change its description")
	}
	if w.title != nil {
		out = append(out, "change its title")
	}
	for _, s := range w.skills {
		out = append(out, "update skill "+s)
	}
	for _, s := range w.skillsRemoved {
		out = append(out, "remove skill "+s)
	}
	if len(w.grant) > 0 {
		out = append(out, "let it use MCP "+plural("server", len(w.grant))+" "+strings.Join(w.grant, ", "))
	}
	for _, s := range w.edit {
		out = append(out, "edit MCP server "+s)
	}
	if len(w.revoke) > 0 {
		out = append(out, "stop it using MCP "+plural("server", len(w.revoke))+" "+strings.Join(w.revoke, ", "))
	}
	return out
}

func plural(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// list joins names as English: a, b and c.
func list(names []string) string {
	names = slices.Clone(names)
	slices.Sort(names)
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}
