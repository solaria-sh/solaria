// Package providers lists the providers compiled into Solaria.
package providers

import (
	"fmt"
	"slices"
	"strings"

	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/providers/claudeagentsdk"
	"github.com/solaria-sh/solaria/internal/providers/claudecode"
	"github.com/solaria-sh/solaria/internal/providers/gitagent"
	"github.com/solaria-sh/solaria/internal/providers/managedagents"
	"github.com/solaria-sh/solaria/internal/providers/openbot"
	"github.com/solaria-sh/solaria/internal/providers/stub"
)

var factories = map[string]provider.Factory{
	claudeagentsdk.Name: claudeagentsdk.New,
	claudecode.Name:     claudecode.New,
	gitagent.Name:       gitagent.New,
	managedagents.Name:  managedagents.New,
	openbot.Name:        openbot.New,
	stub.Name:           stub.New,
}

// Names lists the available providers, sorted.
func Names() []string {
	names := make([]string, 0, len(factories))
	for n := range factories {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// New creates the named provider.
func New(name string, opts provider.Options) (provider.Provider, error) {
	f, ok := factories[name]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q; this build has %s", name, strings.Join(Names(), ", "))
	}
	return f(opts)
}
