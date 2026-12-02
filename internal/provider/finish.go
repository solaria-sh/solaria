package provider

import "context"

// Finisher is implemented by providers that finish an apply as a whole,
// after every step has run, such as openbot, which writes one import file
// for every agent the apply creates and lists the steps a person takes in
// the host's app (ADR 0026). The engine calls Finish once per provider,
// also when a step failed, so the steps for what was applied are never
// lost.
type Finisher interface {
	Finish(ctx context.Context) (*Handoff, error)
}

// Handoff is what a person does on the host to finish an apply.
type Handoff struct {
	// Title heads the steps, such as "Finish in OpenBot".
	Title string
	// File holds the same steps, relative to the project directory, with
	// forward slashes.
	File string
	// Steps are the steps in order, each one line.
	Steps []string
}
