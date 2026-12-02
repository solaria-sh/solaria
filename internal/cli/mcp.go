package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/providers"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/signin"
)

// signinStore keeps targets' MCP OAuth sign-ins. Tests replace it.
var signinStore signin.Store = signin.Keychain{}

// openBrowser opens a URL in the person's browser. Tests replace it.
var openBrowser = func(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}

func newMCPCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Sign targets in to remote MCP servers that use MCP OAuth",
		Long: `A remote MCP server whose remote sets oauth signs each target in with MCP
OAuth (ADR 0025). These commands keep a target's sign-ins in the OS
keychain, one per target and server: login signs in, token hands a run
its access token, status shows each sign-in, and logout forgets one.

A target acts as the account that signed in for it. Sign a shared target
in with an account meant for it, such as a bot or service account.`,
	}
	cmd.AddCommand(newMCPLoginCommand(), newMCPLogoutCommand(), newMCPTokenCommand(), newMCPStatusCommand())
	return cmd
}

// signInRemote finds the remote of an McpServer that signs in with MCP
// OAuth.
func signInRemote(set *config.Set, server string) (*v1alpha1.MCPRemote, error) {
	r := set.Lookup(v1alpha1.KindMcpServer, server)
	if r == nil {
		return nil, fmt.Errorf("no McpServer named %q", server)
	}
	rem := resolve.PreferredRemote(r.McpServer().Spec)
	if rem == nil || rem.OAuth == nil {
		return nil, fmt.Errorf("McpServer %q doesn't sign in with MCP OAuth; set oauth on its remote", server)
	}
	return rem, nil
}

func needTarget(set *config.Set, env string) (*config.Resource, error) {
	t := set.Lookup(v1alpha1.KindTarget, env)
	if t == nil {
		return nil, fmt.Errorf("no Target named %q", env)
	}
	return t, nil
}

func newMCPLoginCommand() *cobra.Command {
	var env string
	cmd := &cobra.Command{
		Use:   "login <server> -t <target> [path...]",
		Short: "Sign a target in to an MCP server",
		Long: `Login signs the target in to the McpServer by the MCP authorization
specification: it opens the authorization server's page in the browser,
or prints its URL to open, and waits for the redirect. The tokens go to
the OS keychain, under the target and the server's URL; they never reach
the configuration, state or plans.

Runs on claude-agent-sdk and gitagent read the access token through
solaria mcp token. On managed-agents, apply sends the sign-in to the
target's vault, which refreshes it on its own, and the keychain forgets
it. Sign in again to switch accounts or after a sign-in is revoked.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := loadProject(cmd, args[1:])
			if err != nil {
				return err
			}
			target, err := needTarget(set, env)
			if err != nil {
				return err
			}
			rem, err := signInRemote(set, args[0])
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), 10*time.Minute)
			defer cancel()
			g, err := signin.Login(ctx, signin.LoginOptions{
				URL:   rem.URL,
				OAuth: *rem.OAuth,
				Open:  openBrowser,
				Out:   cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}
			if err := signinStore.Put(env, rem.URL, g); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Signed Target %q in to McpServer/%s (%s).\n", env, args[0], rem.URL)
			if !g.ExpiresAt.IsZero() {
				_, _ = fmt.Fprintf(out, "The access token expires at %s", g.ExpiresAt.UTC().Format("2006-01-02 15:04 MST"))
				if g.RefreshToken != "" {
					_, _ = fmt.Fprint(out, "; it's refreshed when needed")
				}
				_, _ = fmt.Fprintln(out, ".")
			}
			if target.Target().Spec.Provider == "managed-agents" {
				_, _ = fmt.Fprintf(out, "The next solaria apply -t %s sends it to the vault that grants it, and the keychain then forgets it.\n", env)
			}
			_, err = fmt.Fprintln(out, "Runs and routines in this target act as the account you signed in with.")
			return err
		},
	}
	cmd.Flags().StringVarP(&env, "target", "t", "", "target to sign in")
	_ = cmd.MarkFlagRequired("target")
	return cmd
}

func newMCPLogoutCommand() *cobra.Command {
	var env string
	cmd := &cobra.Command{
		Use:   "logout <server> -t <target> [path...]",
		Short: "Forget a target's sign-in to an MCP server",
		Long: `Logout deletes the target's tokens for the McpServer from the OS
keychain. A sign-in already sent to a host vault stays there until the
vault's credential is replaced or removed.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := loadProject(cmd, args[1:])
			if err != nil {
				return err
			}
			rem, err := signInRemote(set, args[0])
			if err != nil {
				return err
			}
			g, err := signinStore.Get(env, rem.URL)
			if err != nil {
				return err
			}
			if g == nil {
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Target %q isn't signed in to McpServer/%s; nothing to do.\n", env, args[0])
				return err
			}
			if err := signinStore.Delete(env, rem.URL); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed Target %q out of McpServer/%s.\n", env, args[0])
			return err
		},
	}
	cmd.Flags().StringVarP(&env, "target", "t", "", "target to sign out")
	_ = cmd.MarkFlagRequired("target")
	return cmd
}

func newMCPTokenCommand() *cobra.Command {
	var env, serverURL string
	cmd := &cobra.Command{
		Use:   "token <server> -t <target> [--url <url>] [path...]",
		Short: "Print a valid access token for a run",
		Long: `Token prints the target's access token for the McpServer, refreshing it
first when it expires within five minutes, for a run to read:

  SOLARIA_MCP_OAUTH_TRACKER="$(solaria mcp token tracker -t dev --url https://…)" node …/launch.mjs

The run command solaria status shows does this already. With --url, token
reads no configuration, so it works from any folder.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			u := serverURL
			if u == "" {
				set, err := loadProject(cmd, args[1:])
				if err != nil {
					return err
				}
				rem, err := signInRemote(set, args[0])
				if err != nil {
					return err
				}
				u = rem.URL
			}
			tokens := &signin.Tokens{Store: signinStore}
			tok, err := tokens.Token(cmd.Context(), env, u)
			var nse *signin.NotSignedInError
			if errors.As(err, &nse) {
				return fmt.Errorf("%w; run solaria mcp login %s -t %s", err, args[0], env)
			}
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), tok)
			return err
		},
	}
	cmd.Flags().StringVarP(&env, "target", "t", "", "target whose sign-in to use")
	cmd.Flags().StringVar(&serverURL, "url", "", "the server's remote URL, instead of reading the configuration")
	_ = cmd.MarkFlagRequired("target")
	return cmd
}

// signInUse is one sign-in a target's agents use.
type signInUse struct {
	server, url string
	agents      []string
}

func newMCPStatusCommand() *cobra.Command {
	var f projectFlags
	cmd := &cobra.Command{
		Use:   "status -t <target> [path...]",
		Short: "Show a target's MCP OAuth sign-ins",
		Long: `Status lists the MCP servers the target's agents sign in to, with the
target's sign-in to each in the OS keychain: none, or when its access
token expires and whether it can be refreshed. For a sign-in already sent
to a host vault, it asks the host whether it still works.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := loadProject(cmd, args)
			if err != nil {
				return err
			}
			if _, err := needTarget(set, f.env); err != nil {
				return err
			}
			agents, err := resolve.Target(set, f.env)
			if err != nil {
				return err
			}
			var uses []*signInUse
			for i := range agents {
				for _, s := range agents[i].SignIns() {
					j := slices.IndexFunc(uses, func(u *signInUse) bool { return u.server == s.Server })
					if j < 0 {
						uses = append(uses, &signInUse{server: s.Server, url: s.Remote.URL})
						j = len(uses) - 1
					}
					uses[j].agents = append(uses[j].agents, agents[i].ID())
				}
			}
			out := cmd.OutOrStdout()
			if len(uses) == 0 {
				_, err := fmt.Fprintf(out, "No agent of Target %q signs in to an MCP server.\n", f.env)
				return err
			}
			slices.SortFunc(uses, func(a, b *signInUse) int { return strings.Compare(a.server, b.server) })
			host, err := hostSignIns(cmd.Context(), set, &f)
			if err != nil {
				return err
			}
			tokens := &signin.Tokens{Store: signinStore}
			_, _ = fmt.Fprintf(out, "Target %s\n\n", f.env)
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			for _, u := range uses {
				g, err := signinStore.Get(f.env, u.url)
				if err != nil {
					return err
				}
				var what []string
				if s, ok := host[u.url]; ok {
					what = append(what, "on the host: "+s)
				}
				switch {
				case g == nil && len(what) == 0:
					what = append(what, "not signed in; run solaria mcp login "+u.server+" -t "+f.env)
				case g == nil:
				case g.ExpiresAt.IsZero():
					what = append(what, "signed in")
				case !tokens.Fresh(g) && g.RefreshToken == "":
					what = append(what, "signed in, expired "+g.ExpiresAt.UTC().Format("2006-01-02 15:04 MST")+"; sign in again")
				default:
					s := "signed in, expires " + g.ExpiresAt.UTC().Format("2006-01-02 15:04 MST")
					if g.RefreshToken != "" {
						s += ", refreshable"
					}
					what = append(what, s)
				}
				_, _ = fmt.Fprintf(tw, "  McpServer/%s\t%s\t%s\t%s\n", u.server, u.url, strings.Join(what, "; "), strings.Join(u.agents, ", "))
			}
			return tw.Flush()
		},
	}
	f.register(cmd, true)
	return cmd
}

// hostSignIns asks the target's provider about the sign-ins its host
// vaults hold, by server URL, when the provider keeps them.
func hostSignIns(ctx context.Context, set *config.Set, f *projectFlags) (map[string]string, error) {
	backend, err := stateBackend(set, f.env, f.stateDir)
	if err != nil {
		return nil, err
	}
	st, err := backend.Read(f.env)
	if err != nil || st == nil || len(st.Vaults) == 0 {
		return nil, err
	}
	out := map[string]string{}
	for _, id := range st.VaultIDs() {
		e := st.Vaults[id]
		p, err := providers.New(e.Provider, provider.Options{Target: f.env, WorkDir: ".", SignIns: signinStore})
		if err != nil {
			return nil, err
		}
		sh, ok := p.(provider.SignInHost)
		if !ok {
			continue
		}
		got, err := sh.CheckSignIns(ctx, e)
		if err != nil {
			return nil, err
		}
		for u, s := range got {
			out[u] = s + " (" + id + ")"
		}
	}
	return out, nil
}
