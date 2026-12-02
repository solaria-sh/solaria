package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/solaria-sh/solaria/internal/signin"
)

var update = flag.Bool("update", false, "rewrite expected output in test scripts")

// TestMain lets test scripts run the solaria command in-process.
func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"solaria": func() {
			// Scripts keep sign-ins in files, never the OS keychain.
			if dir := os.Getenv("SOLARIA_TEST_SIGN_IN_DIR"); dir != "" {
				signinStore = fileStore{dir: dir}
			}
			os.Exit(Main())
		},
	})
}

// TestScripts runs the end-to-end scripts in testdata/script. Each script is
// a txtar archive: commands to run, then the files they run against. Run
// with -update to rewrite expected output after an intended change.
func TestScripts(t *testing.T) {
	examples, err := filepath.Abs("../../examples")
	if err != nil {
		t.Fatal(err)
	}
	testscript.Run(t, testscript.Params{
		Dir: "testdata/script",
		Setup: func(env *testscript.Env) error {
			env.Setenv("EXAMPLES", examples)
			env.Setenv("SOLARIA_TEST_SIGN_IN_DIR", filepath.Join(env.WorkDir, "sign-ins"))
			return nil
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"replace": replaceCmd,
			"signin":  signinCmd,
		},
		UpdateScripts:       *update,
		RequireExplicitExec: true,
	})
}

// replaceCmd implements "replace file old new": it replaces the first old
// with new in file, where \n in either means a newline. It fails if old
// isn't there, so a script can't silently test nothing.
func replaceCmd(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 3 {
		ts.Fatalf("usage: replace file old new")
	}
	path := ts.MkAbs(args[0])
	old := strings.ReplaceAll(args[1], `\n`, "\n")
	repl := strings.ReplaceAll(args[2], `\n`, "\n")
	data := ts.ReadFile(args[0])
	if !strings.Contains(data, old) {
		ts.Fatalf("replace: %s has no %q", args[0], old)
	}
	ts.Check(os.WriteFile(path, []byte(strings.Replace(data, old, repl, 1)), 0o644))
}

// fileStore keeps sign-ins in files, one per target and URL, for scripts.
type fileStore struct{ dir string }

func (f fileStore) path(target, url string) string {
	sum := sha256.Sum256([]byte(target + " " + url))
	return filepath.Join(f.dir, hex.EncodeToString(sum[:8])+".json")
}

func (f fileStore) Get(target, url string) (*signin.Grant, error) {
	b, err := os.ReadFile(f.path(target, url))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g signin.Grant
	return &g, json.Unmarshal(b, &g)
}

func (f fileStore) Put(target, url string, g *signin.Grant) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(f.path(target, url), b, 0o600)
}

func (f fileStore) Delete(target, url string) error {
	err := os.Remove(f.path(target, url))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// signinCmd implements "signin target url token": it signs the target in
// to the server with an access token valid for a day, as solaria mcp
// login would.
func signinCmd(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 3 {
		ts.Fatalf("usage: signin target url token")
	}
	g := &signin.Grant{
		AccessToken: args[2], ExpiresAt: time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second), RefreshToken: "refresh-" + args[2],
		ClientID: signin.ClientMetadataURL, TokenEndpointAuth: "none", TokenEndpoint: "https://auth.example/token", Resource: args[1],
	}
	ts.Check(fileStore{dir: ts.Getenv("SOLARIA_TEST_SIGN_IN_DIR")}.Put(args[0], args[1], g))
}
