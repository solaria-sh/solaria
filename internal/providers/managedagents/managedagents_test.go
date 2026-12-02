package managedagents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
	"github.com/solaria-sh/solaria/internal/config"
	"github.com/solaria-sh/solaria/internal/engine"
	"github.com/solaria-sh/solaria/internal/provider"
	"github.com/solaria-sh/solaria/internal/providers/container"
	"github.com/solaria-sh/solaria/internal/resolve"
	"github.com/solaria-sh/solaria/internal/signin"
	"github.com/solaria-sh/solaria/internal/state"
	"github.com/solaria-sh/solaria/internal/validate"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fakeAPI is an in-memory Managed Agents API. It keeps a transcript of
// the requests it receives, which the tests compare with golden files.
type fakeAPI struct {
	url        string
	mu         sync.Mutex
	transcript strings.Builder
	seq        int
	agents     map[string]*fakeAgent
	envs       map[string]*fakeEnv
	skills     map[string][]string // skill ID → version IDs
	vaults     map[string]*fakeVault
	deploys    map[string]*fakeDeploy
}

// fakeDeploy keeps a deployment's fields as they were last sent.
type fakeDeploy struct {
	fields   map[string]any
	paused   bool
	archived bool
}

type fakeVault struct {
	name     string
	archived bool
	creds    map[string]*fakeCred
}

// fakeCred keeps the value it was sent, which the transcript hides.
type fakeCred struct {
	auth    map[string]any
	value   string
	updated int
}

type fakeAgent struct {
	version  int64
	archived bool
}

type fakeEnv struct {
	updated  int
	archived bool
	// inUse makes delete fail, as when sessions refer to it.
	inUse bool
}

func newFakeAPI(t *testing.T) (*fakeAPI, anthropic.Client) {
	f := &fakeAPI{agents: map[string]*fakeAgent{}, envs: map[string]*fakeEnv{}, skills: map[string][]string{}, vaults: map[string]*fakeVault{}, deploys: map[string]*fakeDeploy{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	client := anthropic.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"), option.WithMaxRetries(0))
	return f, client
}

func (f *fakeAPI) id(prefix string) string {
	f.seq++
	return fmt.Sprintf("%s_%02d", prefix, f.seq)
}

func (f *fakeAPI) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.transcript.String()
	f.transcript.Reset()
	return s
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, err := f.record(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/agents") || strings.HasPrefix(r.URL.Path, "/v1/environments") || strings.HasPrefix(r.URL.Path, "/v1/vaults") || strings.HasPrefix(r.URL.Path, "/v1/deployments") {
		if !strings.Contains(r.Header.Get("anthropic-beta"), "managed-agents-2026-04-01") {
			fail(w, http.StatusBadRequest, "missing the managed-agents beta header")
			return
		}
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")[1:]
	route := r.Method + " " + strings.Join(pattern(parts), "/")
	switch route {
	case "POST agents":
		id := f.id("agent")
		f.agents[id] = &fakeAgent{version: 1}
		reply(w, agentJSON(id, f.agents[id]))
	case "GET agents/*", "POST agents/*", "POST agents/*/archive":
		a := f.agents[parts[1]]
		if a == nil {
			fail(w, http.StatusNotFound, "no such agent")
			return
		}
		switch {
		case r.Method == http.MethodPost && len(parts) == 3:
			if a.archived {
				fail(w, http.StatusBadRequest, "agent is already archived")
				return
			}
			a.archived = true
		case r.Method == http.MethodPost:
			var req struct{ Version int64 }
			_ = json.Unmarshal(body, &req)
			if req.Version != a.version {
				fail(w, http.StatusConflict, fmt.Sprintf("version %d is not the latest (%d)", req.Version, a.version))
				return
			}
			a.version++
		}
		reply(w, agentJSON(parts[1], a))
	case "POST environments":
		id := f.id("env")
		f.envs[id] = &fakeEnv{updated: f.seq}
		reply(w, envJSON(id, f.envs[id]))
	case "GET environments/*", "POST environments/*", "DELETE environments/*", "POST environments/*/archive":
		e := f.envs[parts[1]]
		if e == nil {
			fail(w, http.StatusNotFound, "no such environment")
			return
		}
		switch {
		case r.Method == http.MethodDelete && e.inUse:
			fail(w, http.StatusConflict, "sessions refer to this environment")
			return
		case r.Method == http.MethodDelete:
			delete(f.envs, parts[1])
			reply(w, map[string]any{"id": parts[1], "type": "environment_deleted"})
			return
		case len(parts) == 3:
			e.archived = true
		case r.Method == http.MethodPost:
			f.seq++
			e.updated = f.seq
		}
		reply(w, envJSON(parts[1], e))
	case "POST skills":
		id := f.id("skill")
		v := f.id("skillver")
		f.skills[id] = []string{v}
		reply(w, map[string]any{"id": id, "latest_version_id": v, "display_name": "triage", "type": "skill"})
	case "POST skills/*/versions", "GET skills/*/versions":
		vs, ok := f.skills[parts[1]]
		if !ok {
			fail(w, http.StatusNotFound, "no such skill")
			return
		}
		if r.Method == http.MethodGet {
			var data []map[string]any
			for _, v := range vs {
				data = append(data, map[string]any{"id": v, "skill_id": parts[1], "type": "skill_version"})
			}
			reply(w, map[string]any{"data": data, "next_page": nil})
			return
		}
		v := f.id("skillver")
		f.skills[parts[1]] = append(vs, v)
		reply(w, map[string]any{"id": v, "skill_id": parts[1], "type": "skill_version"})
	case "DELETE skills/*/versions/*":
		vs := f.skills[parts[1]]
		if !slices.Contains(vs, parts[3]) {
			fail(w, http.StatusNotFound, "no such skill version")
			return
		}
		f.skills[parts[1]] = slices.DeleteFunc(vs, func(v string) bool { return v == parts[3] })
		reply(w, map[string]any{"id": parts[3], "type": "skill_version_deleted"})
	case "DELETE skills/*":
		if len(f.skills[parts[1]]) > 0 {
			fail(w, http.StatusBadRequest, "delete the skill's versions first")
			return
		}
		delete(f.skills, parts[1])
		reply(w, map[string]any{"id": parts[1], "type": "skill_deleted"})
	case "POST deployments":
		var fields map[string]any
		_ = json.Unmarshal(body, &fields)
		id := f.id("depl")
		f.deploys[id] = &fakeDeploy{fields: fields}
		reply(w, deployJSON(id, f.deploys[id]))
	case "GET deployments/*", "POST deployments/*", "POST deployments/*/archive":
		d := f.deploys[parts[1]]
		if d == nil {
			fail(w, http.StatusNotFound, "no such deployment")
			return
		}
		switch {
		case r.Method == http.MethodPost && len(parts) == 3:
			if d.archived {
				fail(w, http.StatusBadRequest, "deployment is already archived")
				return
			}
			d.archived = true
		case r.Method == http.MethodPost:
			var fields map[string]any
			_ = json.Unmarshal(body, &fields)
			maps.Copy(d.fields, fields)
		}
		reply(w, deployJSON(parts[1], d))
	case "POST vaults":
		var req struct {
			DisplayName string `json:"display_name"`
		}
		_ = json.Unmarshal(body, &req)
		id := f.id("vlt")
		f.vaults[id] = &fakeVault{name: req.DisplayName, creds: map[string]*fakeCred{}}
		reply(w, vaultJSON(id, f.vaults[id]))
	case "GET vaults/*", "POST vaults/*", "DELETE vaults/*":
		v := f.vaults[parts[1]]
		if v == nil {
			fail(w, http.StatusNotFound, "no such vault")
			return
		}
		switch r.Method {
		case http.MethodDelete:
			delete(f.vaults, parts[1])
			reply(w, map[string]any{"id": parts[1], "type": "vault_deleted"})
			return
		case http.MethodPost:
			var req struct {
				DisplayName string `json:"display_name"`
			}
			_ = json.Unmarshal(body, &req)
			v.name = req.DisplayName
		}
		reply(w, vaultJSON(parts[1], v))
	case "POST vaults/*/credentials", "GET vaults/*/credentials":
		v := f.vaults[parts[1]]
		if v == nil {
			fail(w, http.StatusNotFound, "no such vault")
			return
		}
		if r.Method == http.MethodGet {
			data := []map[string]any{}
			for _, id := range slices.Sorted(maps.Keys(v.creds)) {
				data = append(data, credJSON(id, parts[1], v.creds[id]))
			}
			reply(w, map[string]any{"data": data, "next_page": nil})
			return
		}
		var req struct{ Auth map[string]any }
		_ = json.Unmarshal(body, &req)
		id := f.id("vcrd")
		c := &fakeCred{auth: req.Auth, updated: f.seq}
		c.value = takeValue(c.auth)
		v.creds[id] = c
		reply(w, credJSON(id, parts[1], c))
	case "POST vaults/*/credentials/*/mcp_oauth_validate":
		v := f.vaults[parts[1]]
		if v == nil || v.creds[parts[3]] == nil {
			fail(w, http.StatusNotFound, "no such credential")
			return
		}
		reply(w, map[string]any{
			"type": "vault_credential_validation", "credential_id": parts[3], "vault_id": parts[1], "status": "valid",
			"has_refresh_token": true, "mcp_probe": nil, "refresh": nil, "validated_at": "2026-11-05T12:00:00Z",
		})
	case "POST vaults/*/credentials/*", "DELETE vaults/*/credentials/*":
		v := f.vaults[parts[1]]
		if v == nil || v.creds[parts[3]] == nil {
			fail(w, http.StatusNotFound, "no such credential")
			return
		}
		c := v.creds[parts[3]]
		if r.Method == http.MethodDelete {
			delete(v.creds, parts[3])
			reply(w, map[string]any{"id": parts[3], "type": "vault_credential_deleted"})
			return
		}
		var req struct{ Auth map[string]any }
		_ = json.Unmarshal(body, &req)
		if req.Auth["type"] != c.auth["type"] {
			fail(w, http.StatusBadRequest, "a credential's type can't change")
			return
		}
		if val := takeValue(req.Auth); val != "" {
			c.value = val
		}
		f.seq++
		c.updated = f.seq
		reply(w, credJSON(parts[3], parts[1], c))
	default:
		fail(w, http.StatusNotFound, "no route "+route)
	}
}

// takeValue removes a credential's value from its auth, as the host never
// returns it.
func takeValue(auth map[string]any) string {
	if ref, ok := auth["refresh"].(map[string]any); ok {
		delete(ref, "refresh_token")
	}
	for _, k := range []string{"token", "secret_value", "access_token"} {
		if v, ok := auth[k].(string); ok {
			delete(auth, k)
			return v
		}
	}
	return ""
}

func vaultJSON(id string, v *fakeVault) map[string]any {
	m := map[string]any{
		"id": id, "type": "vault", "display_name": v.name, "metadata": map[string]any{},
		"created_at": "2026-11-05T12:00:00Z", "updated_at": "2026-11-05T12:00:00Z", "archived_at": nil,
	}
	if v.archived {
		m["archived_at"] = "2026-11-05T12:59:59Z"
	}
	return m
}

func deployJSON(id string, d *fakeDeploy) map[string]any {
	m := map[string]any{
		"id": id, "type": "deployment", "description": "", "metadata": map[string]any{}, "resources": []any{}, "vault_ids": []any{},
		"status": "active", "paused_reason": nil,
		"created_at": "2026-11-05T12:00:00Z", "updated_at": "2026-11-05T12:00:00Z", "archived_at": nil,
	}
	maps.Copy(m, d.fields)
	if sch, ok := d.fields["schedule"].(map[string]any); ok {
		sch = maps.Clone(sch)
		sch["upcoming_runs_at"] = []any{}
		sch["last_run_at"] = nil
		m["schedule"] = sch
	}
	if d.paused {
		m["status"] = "paused"
		m["paused_reason"] = map[string]any{"type": "manual"}
	}
	if d.archived {
		m["archived_at"] = "2026-11-05T12:59:59Z"
	}
	return m
}

func credJSON(id, vault string, c *fakeCred) map[string]any {
	return map[string]any{
		"id": id, "type": "vault_credential", "vault_id": vault, "auth": c.auth, "metadata": map[string]any{},
		"created_at": "2026-11-05T12:00:00Z", "updated_at": fmt.Sprintf("2026-11-05T12:00:%02dZ", c.updated), "archived_at": nil,
	}
}

// pattern replaces IDs in a path with *.
func pattern(parts []string) []string {
	out := slices.Clone(parts)
	for i := 1; i < len(out); i += 2 {
		out[i] = "*"
	}
	return out
}

// record writes a request to the transcript: its method and path, then its
// JSON body with sorted keys, or a multipart upload's fields and files.
func (f *fakeAPI) record(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&f.transcript, "%s %s\n", r.Method, r.URL.Path)
	ctype, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case ctype == "multipart/form-data":
		mr := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			content, _ := io.ReadAll(part)
			if part.FormName() != "files[]" {
				fmt.Fprintf(&f.transcript, "  field %s: %s\n", part.FormName(), content)
				continue
			}
			// Part.FileName drops folders, which the upload relies on.
			_, disp, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
			fmt.Fprintf(&f.transcript, "  file %s %s (%s):\n", part.FormName(), disp["filename"], part.Header.Get("Content-Type"))
			sc := bufio.NewScanner(strings.NewReader(string(content)))
			for sc.Scan() {
				fmt.Fprintf(&f.transcript, "    | %s\n", sc.Text())
			}
		}
	case len(body) > 0:
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, err
		}
		hideValues(v)
		pretty, _ := json.MarshalIndent(v, "  ", "  ")
		fmt.Fprintf(&f.transcript, "  %s\n", pretty)
	}
	return body, nil
}

// hideValues replaces credential values in a request body with ***, so
// the transcript shows that one was sent but not what it was.
func hideValues(v any) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	for k, val := range m {
		if s, ok := val.(string); ok && (k == "token" || k == "secret_value" || k == "access_token" || k == "refresh_token") && s != "" {
			m[k] = "***"
		}
		hideValues(val)
	}
}

func agentJSON(id string, a *fakeAgent) map[string]any {
	m := map[string]any{"id": id, "type": "agent", "version": a.version, "archived_at": nil}
	if a.archived {
		m["archived_at"] = "2026-11-05T12:00:00Z"
	}
	return m
}

func envJSON(id string, e *fakeEnv) map[string]any {
	m := map[string]any{"id": id, "type": "environment", "updated_at": fmt.Sprintf("2026-11-05T12:00:%02dZ", e.updated), "archived_at": nil}
	if e.archived {
		m["archived_at"] = "2026-11-05T12:59:59Z"
	}
	return m
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": msg}})
}

// fakeDocker records docker calls and keeps containers by name.
type fakeDocker struct {
	calls      []string
	containers map[string]*container.Container
	// listed is what list-tools prints, by server.
	listed map[string][]mcpTool
	// files, when set, adds the Dockerfile and worker.json of each build to
	// the transcript.
	files bool
}

func (d *fakeDocker) Build(_ context.Context, req container.BuildRequest, _ io.Writer) error {
	d.calls = append(d.calls, fmt.Sprintf("build %s --platform %s", req.Tag, req.Platform))
	if !d.files {
		return nil
	}
	for _, name := range []string{req.Dockerfile, filepath.Join(req.Context, "worker.json")} {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		d.calls = append(d.calls, "  file "+filepath.Base(name)+":\n    | "+strings.ReplaceAll(strings.TrimSpace(string(b)), "\n", "\n    | "))
	}
	return nil
}

func (d *fakeDocker) Inspect(context.Context, string) (*container.Image, error) {
	return &container.Image{ID: "sha256:image"}, nil
}

func (d *fakeDocker) Remove(_ context.Context, ref string) error {
	d.calls = append(d.calls, "rmi "+ref)
	return nil
}

func (d *fakeDocker) RunDetached(_ context.Context, req container.RunRequest) (string, error) {
	var secrets []string
	for _, k := range slices.Sorted(maps.Keys(req.Secrets)) {
		secrets = append(secrets, k+"="+strings.Repeat("*", len(req.Secrets[k])))
	}
	d.calls = append(d.calls, fmt.Sprintf("run %s %s --platform %s --memory %s env=%v secrets=%v",
		req.Name, req.Image, req.Platform, req.Memory, req.Env, secrets))
	d.containers[req.Name] = &container.Container{ID: "c1", Image: req.Image, Running: true}
	return "c1", nil
}

// RunOnce answers list-tools with tools for every server in tools.
func (d *fakeDocker) RunOnce(_ context.Context, req container.RunRequest) ([]byte, error) {
	var secrets []string
	for _, k := range slices.Sorted(maps.Keys(req.Secrets)) {
		secrets = append(secrets, k+"="+strings.Repeat("*", len(req.Secrets[k])))
	}
	d.calls = append(d.calls, fmt.Sprintf("run --rm %s %v --platform %s secrets=%v", req.Image, req.Args, req.Platform, secrets))
	if d.listed == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(d.listed)
}

func (d *fakeDocker) InspectContainer(_ context.Context, name string) (*container.Container, error) {
	return d.containers[name], nil
}

func (d *fakeDocker) RemoveContainer(_ context.Context, name string) error {
	d.calls = append(d.calls, "rm "+name)
	delete(d.containers, name)
	return nil
}

// project copies the fixture to a temporary folder the test can edit.
func project(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "project")))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type rig struct {
	t       *testing.T
	signIns *signin.Memory
	dir     string
	api     *fakeAPI
	docker  *fakeDocker
	client  anthropic.Client
	state   *state.Local
	golden  strings.Builder
}

func newRig(t *testing.T) *rig {
	api, client := newFakeAPI(t)
	dir := project(t)
	return &rig{
		t: t, dir: dir, api: api, client: client, signIns: &signin.Memory{},
		docker: &fakeDocker{containers: map[string]*container.Container{}},
		state:  &state.Local{Dir: filepath.Join(dir, ".solaria", "state")},
	}
}

func (r *rig) engine() *engine.Engine {
	r.t.Helper()
	set, diags := config.Load([]string{r.dir})
	diags = append(diags, validate.Validate(set)...)
	if diags.HasErrors() {
		r.t.Fatalf("invalid fixture:\n%s", diags)
	}
	return &engine.Engine{
		Set:     set,
		Backend: r.state,
		WorkDir: r.dir,
		NewProvider: func(_ string, opts provider.Options) (provider.Provider, error) {
			return NewWithClient(opts, r.client, r.docker), nil
		},
		Now:     func() time.Time { return time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC) },
		SignIns: r.signIns,
	}
}

// step plans and applies env, writing the rendered plan, the requests and
// the docker calls to the golden transcript.
func (r *rig) step(title, env string, opts engine.PlanOptions) error {
	r.t.Helper()
	e := r.engine()
	pl, err := e.Plan(context.Background(), env, opts)
	if err != nil {
		r.t.Fatalf("%s: plan: %v", title, err)
	}
	var b strings.Builder
	if err := engine.Render(&b, pl); err != nil {
		r.t.Fatal(err)
	}
	refresh := r.api.take()
	r.docker.calls = nil
	applyErr := e.Apply(context.Background(), pl)
	fmt.Fprintf(&r.golden, "### %s\n--- plan\n%s", title, strings.ReplaceAll(b.String(), r.dir, "$PROJECT"))
	if refresh != "" {
		fmt.Fprintf(&r.golden, "--- refresh requests\n%s", refresh)
	}
	fmt.Fprintf(&r.golden, "--- apply requests\n%s", r.api.take())
	if len(r.docker.calls) > 0 {
		fmt.Fprintf(&r.golden, "--- docker\n%s\n", strings.Join(r.docker.calls, "\n"))
	}
	if applyErr != nil {
		fmt.Fprintf(&r.golden, "--- error\n%s\n", strings.ReplaceAll(applyErr.Error(), r.api.url, "$API"))
	}
	r.golden.WriteString("\n")
	return applyErr
}

func (r *rig) edit(name, content string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) check(name string) {
	r.t.Helper()
	got := r.golden.String()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	if got != string(want) {
		r.t.Errorf("transcript differs from %s; run go test -update to see how:\n%s", path, got)
	}
}

func (r *rig) agentID() string {
	r.t.Helper()
	st, err := r.state.Read("ma-cloud")
	if err != nil {
		r.t.Fatal(err)
	}
	return st.Agents["Agent/reviewer"].Binding.HostID
}

// TestCloudLifecycle drives the engine through a cloud environment's life
// and compares every request with testdata/cloud.golden.
func TestCloudLifecycle(t *testing.T) {
	r := newRig(t)
	refresh := engine.PlanOptions{Refresh: true}
	if err := r.step("create", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}
	st, err := r.state.Read("ma-cloud")
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Agents["Agent/reviewer"].Binding.Runtime; got != "agent_toolset_20260401" {
		t.Errorf("runtime = %q", got)
	}
	if err := r.step("unchanged", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	r.edit("role.md", "You review pull requests for correctness and tests.\n")
	r.edit("skills/triage/SKILL.md", "---\nname: triage\ndescription: Sort review findings by severity.\n---\n\nSort findings: blocking first.\n")
	if err := r.step("edit the instructions and the skill", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// Someone edits the agent in the Console: version 2 becomes 3.
	r.api.agents[r.agentID()].version++
	if err := r.step("changed outside Solaria", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// A plan made without refresh doesn't know about a later change, and
	// the update is refused rather than overwriting it.
	r.api.agents[r.agentID()].version++
	r.edit("role.md", "You review pull requests.\n")
	if err := r.step("stale plan", "ma-cloud", engine.PlanOptions{}); err == nil || !strings.Contains(err.Error(), "plan again, with refresh") {
		t.Errorf("stale apply: err = %v", err)
	}

	// The skill is dropped from the card.
	r.edit("solaria.yaml", strings.Replace(readFile(t, filepath.Join(r.dir, "solaria.yaml")), "  skills: [skills/triage]\n", "", 1))
	if err := r.step("drop the skill", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// A second agent gets a second Environment: a second Managed Agents
	// environment, named after both, which allows MCP servers only if its
	// agents use them.
	project := readFile(t, filepath.Join(r.dir, "solaria.yaml"))
	project = strings.Replace(project, "  environments: [{ref: python}]\n",
		"  environments:\n    - ref: python\n    - ref: plain\n      agents: {selector: {matchLabels: {sandbox: plain}}}\n", 1)
	project += "---\napiVersion: solaria.sh/v1alpha1\nkind: Environment\nmetadata: {name: plain}\nspec: {}\n" +
		"---\napiVersion: solaria.sh/v1alpha1\nkind: Agent\nmetadata: {name: summarizer, labels: {sandbox: plain}}\n" +
		"spec: {instructions: [role.md], model: {preferred: anthropic:claude-haiku-5-5}}\n"
	r.edit("solaria.yaml", project)
	if err := r.step("a second Environment", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	r.api.envs[stHost(t, r).Binding.HostID].inUse = true
	if err := r.step("destroy", "ma-cloud", engine.PlanOptions{Refresh: true, Destroy: true}); err != nil {
		t.Fatal(err)
	}
	if len(r.api.skills) != 0 {
		t.Errorf("skills left on the host: %v", r.api.skills)
	}
	r.check("cloud")
}

// TestSelfHostedLifecycle covers the worker: the first apply stops for the
// environment key, the next one starts the worker, and destroy removes it.
func TestSelfHostedLifecycle(t *testing.T) {
	t.Setenv("SOLARIA_TEST_ENVIRONMENT_KEY", "")
	r := newRig(t)
	refresh := engine.PlanOptions{Refresh: true}
	err := r.step("create without a key", "ma-self-hosted", refresh)
	if err == nil || !strings.Contains(err.Error(), "SOLARIA_TEST_ENVIRONMENT_KEY") {
		t.Fatalf("first apply: err = %v", err)
	}

	t.Setenv("SOLARIA_TEST_ENVIRONMENT_KEY", "envkey-secret")
	if err := r.step("start the worker", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	if err := r.step("unchanged", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	delete(r.docker.containers, "solaria-ma-self-hosted-worker")
	if err := r.step("worker stopped", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	if err := r.step("destroy", "ma-self-hosted", engine.PlanOptions{Refresh: true, Destroy: true}); err != nil {
		t.Fatal(err)
	}
	if len(r.api.envs) != 0 || len(r.docker.containers) != 0 {
		t.Errorf("left over: environments %v, containers %v", r.api.envs, r.docker.containers)
	}
	if strings.Contains(r.golden.String(), "envkey-secret") {
		t.Error("the environment key reached the transcript")
	}
	r.check("self-hosted")
}

// stdioProject adds an agent whose McpServer has only an npm package, so
// the self-hosted worker runs it (ADR 0021).
func stdioProject(r *rig, version, allow string) {
	r.edit("files.yaml", `apiVersion: solaria.sh/v1alpha1
kind: Agent
metadata: {name: scribe}
spec:
  instructions: [role.md]
  model: {preferred: anthropic:claude-sonnet-5-5}
  tools:
    mcp: [{ref: files`+allow+`}]
---
apiVersion: solaria.sh/v1alpha1
kind: McpServer
metadata: {name: files}
spec:
  packages:
    - registryType: npm
      identifier: "@example/files-mcp"
      version: "`+version+`"
      transport: {type: stdio}
      packageArguments: [{type: named, name: --root, value: /workspace}]
      environmentVariables:
        - {name: FILES_TOKEN, secretRef: FILES_TOKEN}
        - {name: FILES_MODE, value: strict}
`)
}

// TestWorkerRunsStdioServers covers a server without a remote on
// self-hosted: the worker image installs it, apply lists its tools once
// and declares them on the agent, and later plans render from state.
func TestWorkerRunsStdioServers(t *testing.T) {
	t.Setenv("SOLARIA_TEST_ENVIRONMENT_KEY", "envkey-secret")
	t.Setenv("FILES_TOKEN", "files-secret")
	r := newRig(t)
	r.docker.listed = map[string][]mcpTool{"files": {
		{Name: "read_file", Description: "Read a file.", InputSchema: map[string]any{
			"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []any{"path"}, "additionalProperties": false,
		}},
		{Name: "write_file", InputSchema: map[string]any{"type": "object"}},
	}}
	stdioProject(r, "1.2.0", "")
	r.docker.files = true
	refresh := engine.PlanOptions{Refresh: true}
	if err := r.step("create", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	st, err := r.state.Read("ma-self-hosted")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Environments["Environment/tools"].Binding.Outputs[outToolsPrefix+"files"], "read_file") {
		t.Errorf("state has no tool list: %v", st.Environments["Environment/tools"].Binding.Outputs)
	}
	r.docker.files = false
	if err := r.step("unchanged", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	stdioProject(r, "1.2.0", ", allowTools: [read_file]")
	if err := r.step("narrow with allowTools", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	stdioProject(r, "1.3.0", ", allowTools: [read_file]")
	if err := r.step("a new version of the server", "ma-self-hosted", refresh); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.golden.String(), "files-secret") || strings.Contains(r.golden.String(), "envkey-secret") {
		t.Error("a secret reached the transcript")
	}
	r.check("self-hosted-stdio")
}

func TestWorkerDockerfileGolden(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("testdata", "project"))
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	r.dir = dir
	set, _ := config.Load([]string{dir})
	target := set.Lookup("Target", "ma-self-hosted").Target()
	sb := set.Lookup("Environment", "tools").Environment().Spec
	e := &provider.Environment{Name: "tools", Target: "ma-self-hosted", Spec: &target.Spec, Dir: dir, Sandbox: &sb, SandboxDir: dir}
	w, err := renderWorker(e, settings{platform: "linux/amd64"})
	if err != nil {
		t.Fatal(err)
	}
	r.golden.Write(w.files["Dockerfile"])
	fmt.Fprintf(&r.golden, "=== image\n%s\n", w.image)
	r.check("worker-dockerfile")
}

// TestWorkerModuleMatches keeps the worker's SDK versions in step with
// Solaria's, so the embedded go.sum stays valid. Dependabot bumps only
// go.mod, so its pull requests fail here until someone runs make worker-mod.
func TestWorkerModuleMatches(t *testing.T) {
	solaria := readFile(t, filepath.Join("..", "..", "..", "go.mod"))
	for _, mod := range []string{"github.com/anthropics/anthropic-sdk-go/v2", "github.com/modelcontextprotocol/go-sdk"} {
		want := requireOf(t, solaria, mod)
		if got := requireOf(t, string(workerGoMod), mod); got != want {
			t.Errorf("worker/go.mod.txt requires %s %s, Solaria %s; run make worker-mod, then go test ./internal/providers/managedagents -update", mod, got, want)
		}
	}
}

func requireOf(t *testing.T, gomod, mod string) string {
	t.Helper()
	for _, line := range strings.Split(gomod, "\n") {
		if f := strings.Fields(line); len(f) >= 2 && slices.Contains(f, mod) {
			return f[slices.Index(f, mod)+1]
		}
	}
	t.Fatalf("no %s requirement", mod)
	return ""
}

func TestValidateEnvironment(t *testing.T) {
	r := newRig(t)
	r.edit("solaria.yaml", strings.NewReplacer(
		"packageManagers: true}", "packageManagers: false}\n  resources: {memory: 16Gi, disk: 2Gi}",
		"  providers:\n    managed-agents: {namePrefix: solaria-test-}", "  telemetry: {endpoint: \"http://localhost:4318\"}\n  providers:\n    managed-agents: {namePrefix: solaria-test-, platform: linux/arm64, colour: blue}",
	).Replace(readFile(t, filepath.Join(r.dir, "solaria.yaml"))))
	_, err := r.engine().Plan(context.Background(), "ma-cloud", engine.PlanOptions{})
	var failed *engine.FailedError
	if !errors.As(err, &failed) {
		t.Fatalf("plan: err = %v, want the errors below", err)
	}
	got := failed.Diagnostics.String()
	for _, want := range []string{
		"error: Environment \"python\": spec.packages need spec.network.packageManagers: true",
		"error: Environment \"python\": spec.resources.memory is 16Gi, above the cloud sandbox's fixed 8Gi",
		"warning: Environment \"python\": spec.resources.disk is ignored",
		"warning: telemetry is ignored",
		"warning: providers.managed-agents.colour isn't a setting",
		"warning: providers.managed-agents.platform only applies to the self-hosted placement",
		"warning: Environment \"python\": network is limited, so web_fetch and web_search reach only spec.network.allow hosts (used by reviewer)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("diagnostics lack %q:\n%s", want, got)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func stHost(t *testing.T, r *rig) *state.EnvironmentEntry {
	t.Helper()
	st, err := r.state.Read("ma-cloud")
	if err != nil {
		t.Fatal(err)
	}
	return st.Environments["Environment/python"]
}

// vaultProject adds a Vault to the fixture: a bearer token for the docs
// server and a variable for a CLI.
func vaultProject(r *rig) {
	r.t.Helper()
	y := readFile(r.t, filepath.Join(r.dir, "solaria.yaml"))
	y = strings.Replace(y, "  permissions: {ask: {builtin: {managed-agents: [bash]}}}\n", "  permissions: {ask: {builtin: {managed-agents: [bash]}}}\n  vaults: [{ref: tools}]\n", 1)
	y = strings.Replace(y, "      url: https://docs.example.com/mcp\n", "      url: https://docs.example.com/mcp\n      headers: [{name: Authorization, secretRef: DOCS_TOKEN}]\n", 1)
	y += `---
apiVersion: solaria.sh/v1alpha1
kind: Vault
metadata: {name: tools}
spec:
  credentials:
    - name: docs
      secretRef: DOCS_TOKEN
      for: {mcpServer: {ref: docs}}
    - name: gh
      secretRef: GH_PAT
      for: {env: GH_TOKEN}
`
	r.edit("solaria.yaml", y)
}

// values returns the values the fake host holds, by credential display
// order (the vault's credentials sorted by ID).
func (r *rig) values() []string {
	r.t.Helper()
	var out []string
	for _, v := range r.api.vaults {
		for _, id := range slices.Sorted(maps.Keys(v.creds)) {
			out = append(out, v.creds[id].value)
		}
	}
	return out
}

// TestVaultLifecycle drives a host vault through its life (ADR 0016) and
// compares every request with testdata/vault.golden. Values reach the
// host, never the transcript, plan or state.
func TestVaultLifecycle(t *testing.T) {
	t.Setenv("DOCS_TOKEN", "Bearer docs-secret-1")
	t.Setenv("GH_PAT", "gh-secret-1")
	r := newRig(t)
	vaultProject(r)
	refresh := engine.PlanOptions{Refresh: true}
	if err := r.step("create", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}
	// The host adds "Bearer " to an MCP token itself.
	if got := r.values(); !slices.Equal(got, []string{"docs-secret-1", "gh-secret-1"}) {
		t.Errorf("values after create: %q", got)
	}
	if err := r.step("unchanged", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// State can't see a changed value; --rotate-secrets sends them again.
	t.Setenv("DOCS_TOKEN", "docs-secret-2")
	t.Setenv("GH_PAT", "gh-secret-2")
	if err := r.step("rotate", "ma-cloud", engine.PlanOptions{Refresh: true, RotateSecrets: true}); err != nil {
		t.Fatal(err)
	}
	if got := r.values(); !slices.Equal(got, []string{"docs-secret-2", "gh-secret-2"}) {
		t.Errorf("values after rotate: %q", got)
	}

	// A new secret for the same target updates the credential; a new
	// variable needs a new credential.
	t.Setenv("GH_PAT_2", "gh-secret-3")
	y := readFile(t, filepath.Join(r.dir, "solaria.yaml"))
	y = strings.Replace(y, "secretRef: GH_PAT\n      for: {env: GH_TOKEN}", "secretRef: GH_PAT_2\n      for: {env: GITHUB_TOKEN}", 1)
	r.edit("solaria.yaml", y)
	if err := r.step("change the variable and its secret", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// A missing secret stops apply before any host call.
	t.Setenv("DOCS_TOKEN", "")
	if err := os.Unsetenv("DOCS_TOKEN"); err != nil {
		t.Fatal(err)
	}
	err := r.step("rotate without a secret", "ma-cloud", engine.PlanOptions{Refresh: true, RotateSecrets: true})
	if err == nil || !strings.Contains(err.Error(), "secrets not set in the environment variables: DOCS_TOKEN") {
		t.Errorf("rotate without a secret: err = %v", err)
	}
	t.Setenv("DOCS_TOKEN", "docs-secret-2")

	// Someone deletes the vault in the Console.
	for id := range r.api.vaults {
		delete(r.api.vaults, id)
	}
	if err := r.step("deleted outside Solaria", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	if err := r.step("destroy", "ma-cloud", engine.PlanOptions{Refresh: true, Destroy: true}); err != nil {
		t.Fatal(err)
	}
	if len(r.api.vaults) != 0 {
		t.Errorf("vaults left on the host: %v", r.api.vaults)
	}
	stateFile, _ := os.ReadFile(filepath.Join(r.dir, ".solaria", "state", "ma-cloud.json"))
	for _, secret := range []string{"docs-secret", "gh-secret"} {
		if strings.Contains(r.golden.String(), secret) || strings.Contains(string(stateFile), secret) {
			t.Errorf("a %s value reached the transcript or the state", secret)
		}
	}
	r.check("vault")
}

// signInProject adds a tracker server that signs in with MCP OAuth, which
// the reviewer's vault grants (ADR 0025).
func signInProject(r *rig) {
	r.t.Helper()
	vaultProject(r)
	y := readFile(r.t, filepath.Join(r.dir, "solaria.yaml"))
	y = strings.Replace(y, "      - {ref: docs, allowTools: [search]}\n", "      - {ref: docs, allowTools: [search]}\n      - {ref: tracker}\n", 1)
	y = strings.Replace(y, "    - name: gh\n", "    - name: tracker\n      oauth: {}\n      for: {mcpServer: {ref: tracker}}\n    - name: gh\n", 1)
	y += `---
apiVersion: solaria.sh/v1alpha1
kind: McpServer
metadata: {name: tracker}
spec:
  remotes:
    - type: streamable-http
      url: https://mcp.tracker.example/mcp
      oauth: {scopes: [read]}
`
	r.edit("solaria.yaml", y)
}

const trackerURL = "https://mcp.tracker.example/mcp"

func trackerGrant(n int) *signin.Grant {
	return &signin.Grant{
		AccessToken: fmt.Sprintf("tracker-access-%d", n), ExpiresAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		RefreshToken: fmt.Sprintf("tracker-refresh-%d", n), ClientID: "https://solaria.sh/oauth/client.json",
		TokenEndpointAuth: "none", TokenEndpoint: "https://auth.tracker.example/token", Issuer: "https://auth.tracker.example",
		Resource: trackerURL, Scopes: []string{"read"},
	}
}

// TestVaultSignIn hands a target's MCP OAuth sign-in to its host vault
// (ADR 0025) and compares every request with testdata/vault-signin.golden.
// Tokens reach the host, never the transcript, plan or state, and the
// keychain forgets a sign-in once the host holds it.
func TestVaultSignIn(t *testing.T) {
	t.Setenv("DOCS_TOKEN", "docs-secret-1")
	t.Setenv("GH_PAT", "gh-secret-1")
	r := newRig(t)
	signInProject(r)
	refresh := engine.PlanOptions{Refresh: true}

	// Without a sign-in, plan fails before any host call.
	_, err := r.engine().Plan(context.Background(), "ma-cloud", refresh)
	var failed *engine.FailedError
	if !errors.As(err, &failed) || !strings.Contains(failed.Diagnostics.String(), `credential "tracker" sends Target "ma-cloud"'s MCP OAuth sign-in to https://mcp.tracker.example/mcp: Target "ma-cloud" isn't signed in to https://mcp.tracker.example/mcp; run solaria mcp login tracker -t ma-cloud`) {
		t.Fatalf("plan without a sign-in: err = %v", err)
	}

	if err := r.signIns.Put("ma-cloud", trackerURL, trackerGrant(1)); err != nil {
		t.Fatal(err)
	}
	if err := r.step("create", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}
	if g, _ := r.signIns.Get("ma-cloud", trackerURL); g != nil {
		t.Error("the keychain still holds the sign-in the host was sent")
	}
	if got := r.values(); !slices.Contains(got, "tracker-access-1") {
		t.Errorf("values after create: %q", got)
	}

	// An unchanged plan needs no sign-in.
	if err := r.step("unchanged", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// The host says whether the sign-in still works.
	st, err := r.state.Read("ma-cloud")
	if err != nil {
		t.Fatal(err)
	}
	p := NewWithClient(provider.Options{Target: "ma-cloud"}, r.client, r.docker)
	got, err := p.CheckSignIns(context.Background(), st.Vaults["Vault/tools"])
	if err != nil || got[trackerURL] != "valid" {
		t.Errorf("CheckSignIns = %v, %v", got, err)
	}
	r.api.take()

	// Rotating needs a new sign-in, which replaces the credential.
	_, err = r.engine().Plan(context.Background(), "ma-cloud", engine.PlanOptions{Refresh: true, RotateSecrets: true})
	if !errors.As(err, &failed) {
		t.Fatalf("rotate without a sign-in: err = %v", err)
	}
	r.api.take()
	if err := r.signIns.Put("ma-cloud", trackerURL, trackerGrant(2)); err != nil {
		t.Fatal(err)
	}
	if err := r.step("rotate", "ma-cloud", engine.PlanOptions{Refresh: true, RotateSecrets: true}); err != nil {
		t.Fatal(err)
	}
	if got := r.values(); !slices.Contains(got, "tracker-access-2") || slices.Contains(got, "tracker-access-1") {
		t.Errorf("values after rotate: %q", got)
	}

	stateFile, _ := os.ReadFile(filepath.Join(r.dir, ".solaria", "state", "ma-cloud.json"))
	for _, secret := range []string{"tracker-access", "tracker-refresh"} {
		if strings.Contains(r.golden.String(), secret) || strings.Contains(string(stateFile), secret) {
			t.Errorf("a %s value reached the transcript or the state", secret)
		}
	}
	r.check("vault-signin")
}

// routineProject adds a Routine that ma-cloud runs on weekdays.
func routineProject(r *rig) {
	r.t.Helper()
	y := readFile(r.t, filepath.Join(r.dir, "solaria.yaml"))
	y = strings.Replace(y, "  environments: [{ref: python}]\n", "  environments: [{ref: python}]\n  routines: [{ref: nightly}]\n", 1)
	y += `---
apiVersion: solaria.sh/v1alpha1
kind: Routine
metadata: {name: nightly}
spec:
  description: Reviews what merged today.
  agent: {ref: reviewer}
  schedule: {cron: "0 18 * * 1-5", timezone: America/Sao_Paulo}
  task: {file: nightly.md}
  providers:
    managed-agents:
      budget: {type: limit, max_list_cost: {amount: "5.00", currency: USD}}
`
	r.edit("solaria.yaml", y)
	r.edit("nightly.md", "Review the pull requests merged today.\n")
}

func (r *rig) deployment() *fakeDeploy {
	r.t.Helper()
	if len(r.api.deploys) != 1 {
		r.t.Fatalf("want 1 deployment on the host, have %d", len(r.api.deploys))
	}
	for _, d := range r.api.deploys {
		return d
	}
	return nil
}

// TestRoutineLifecycle drives a deployment through its life (ADR 0024)
// and compares every request with testdata/routine.golden.
func TestRoutineLifecycle(t *testing.T) {
	r := newRig(t)
	routineProject(r)
	refresh := engine.PlanOptions{Refresh: true}
	if err := r.step("create", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}
	if err := r.step("unchanged", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// A new schedule updates the deployment and leaves the agent alone.
	y := readFile(t, filepath.Join(r.dir, "solaria.yaml"))
	r.edit("solaria.yaml", strings.Replace(y, `cron: "0 18 * * 1-5"`, `cron: "30 17 * * 1-5"`, 1))
	if err := r.step("change the schedule", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// A new agent version moves the deployment to it.
	r.edit("role.md", "Review pull requests, and say why.\n")
	if err := r.step("change the agent", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// Someone changes the schedule in the Console; apply puts it back.
	r.deployment().fields["schedule"] = map[string]any{"expression": "0 * * * *", "timezone": "UTC", "type": "cron"}
	if err := r.step("changed outside Solaria", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// A pause isn't in the Routine, so it isn't drift.
	r.deployment().paused = true
	if err := r.step("paused on the host", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}
	if !r.deployment().paused {
		t.Error("apply unpaused the deployment")
	}

	// Someone archives it; apply creates another.
	r.deployment().archived = true
	if err := r.step("archived outside Solaria", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	// The target stops listing it; apply archives it.
	y = readFile(t, filepath.Join(r.dir, "solaria.yaml"))
	r.edit("solaria.yaml", strings.Replace(y, "  routines: [{ref: nightly}]\n", "", 1))
	if err := r.step("no longer listed", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}

	r.edit("solaria.yaml", y)
	if err := r.step("listed again", "ma-cloud", refresh); err != nil {
		t.Fatal(err)
	}
	if err := r.step("destroy", "ma-cloud", engine.PlanOptions{Refresh: true, Destroy: true}); err != nil {
		t.Fatal(err)
	}
	for id, d := range r.api.deploys {
		if !d.archived {
			t.Errorf("deployment %s is still active", id)
		}
	}
	r.check("routine")
}

// TestValidateRoutine covers the deployment fields Solaria sets itself.
func TestValidateRoutine(t *testing.T) {
	r := newRig(t)
	routineProject(r)
	y := readFile(t, filepath.Join(r.dir, "solaria.yaml"))
	r.edit("solaria.yaml", strings.Replace(y, "      budget:", "      schedule: {expression: \"* * * * *\"}\n      budget:", 1))
	_, err := r.engine().Plan(context.Background(), "ma-cloud", engine.PlanOptions{})
	var failed *engine.FailedError
	if !errors.As(err, &failed) {
		t.Fatalf("plan: err = %v, want a diagnostic", err)
	}
	want := "Routine/nightly on managed-agents/cloud: providers.managed-agents.schedule is set from the routine; change spec.schedule instead"
	if got := failed.Diagnostics.String(); !strings.Contains(got, want) || !strings.Contains(got, "solaria.yaml") {
		t.Errorf("diagnostics lack %q in solaria.yaml:\n%s", want, got)
	}
}

// TestWorkerServerErrors covers what plan refuses for servers without a
// remote (ADR 0021).
func TestWorkerServerErrors(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		edit         func(r *rig)
		want         string
	}{{
		name:   "cloud has no worker",
		target: "ma-cloud",
		edit:   func(r *rig) { stdioProject(r, "1.2.0", "") },
		want:   `McpServer "files"`,
	}, {
		name:   "approvals on a worker-run tool",
		target: "ma-self-hosted",
		edit: func(r *rig) {
			stdioProject(r, "1.2.0", "")
			y := readFile(r.t, filepath.Join(r.dir, "files.yaml"))
			r.edit("files.yaml", strings.Replace(y, "  tools:\n", "  permissions: {ask: {mcp: [files/write_file]}}\n  tools:\n", 1))
		},
		want: `permissions.ask lists files/write_file, but McpServer "files" has no remote, so the worker runs it`,
	}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			tc.edit(r)
			_, err := r.engine().Plan(context.Background(), tc.target, engine.PlanOptions{})
			var failed *engine.FailedError
			if !errors.As(err, &failed) {
				t.Fatalf("plan: err = %v, want a failed plan", err)
			}
			if got := failed.Diagnostics.String(); !strings.Contains(got, tc.want) {
				t.Errorf("diagnostics lack %q:\n%s", tc.want, got)
			}
		})
	}
}

func TestStdioPackage(t *testing.T) {
	pkg := v1alpha1.MCPPackage{RegistryType: v1alpha1.RegistryNPM, Identifier: "x", Version: "1.0.0", Transport: v1alpha1.MCPPackageTransport{Type: provider.TransportStdio}}
	stdioOnly := v1alpha1.McpServerSpec{Packages: []v1alpha1.MCPPackage{pkg}}
	both := v1alpha1.McpServerSpec{Packages: []v1alpha1.MCPPackage{pkg}, Remotes: []v1alpha1.MCPRemote{{Type: v1alpha1.RemoteStreamableHTTP, URL: "https://x.example.com/mcp"}}}
	for _, tc := range []struct {
		name      string
		placement string
		spec      v1alpha1.McpServerSpec
		worker    bool
	}{
		{"self-hosted, stdio only", PlacementSelfHosted, stdioOnly, true},
		{"self-hosted, remote first", PlacementSelfHosted, both, false},
		{"cloud has no worker", PlacementCloud, stdioOnly, false},
	} {
		if got := stdioPackage(tc.placement, tc.spec) != nil; got != tc.worker {
			t.Errorf("%s: runs on the worker = %v, want %v", tc.name, got, tc.worker)
		}
	}
}

func TestCheckTools(t *testing.T) {
	tl := toolList{Tools: []mcpTool{
		{Name: "ok", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"a.b": map[string]any{"type": "string"}}}},
		{Name: strings.Repeat("x", 125)},
		{Name: "refs", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"$ref": "#/$defs/a"}}}},
		{Name: "union", InputSchema: map[string]any{"anyOf": []any{map[string]any{"type": "object"}}}},
		{Name: "props", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"a b": map[string]any{}}}},
	}}
	got := checkTools("srv", resolve.MCPServer{}, tl)
	want := []string{
		"tool " + strings.Repeat("x", 125) + " would be declared as srv__" + strings.Repeat("x", 125) + ", but a custom tool's name has 1 to 128 letters, digits, underscores and hyphens",
		"tool refs's input schema uses $ref, which custom tools don't take",
		"tool union's input schema has a top-level anyOf, which custom tools don't take",
		`tool props's input property "a b" isn't 1 to 64 letters, digits, underscores, dots and hyphens`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("checkTools:\n got %q\nwant %q", got, want)
	}
	// allowTools leaves the other tools out, and names only listed ones.
	got = checkTools("srv", resolve.MCPServer{AllowTools: []string{"missing", "ok"}}, tl)
	if want := []string{"allowTools names missing, which the server doesn't list"}; !slices.Equal(got, want) {
		t.Errorf("checkTools with allowTools: %q, want %q", got, want)
	}
}

func TestCustomTools(t *testing.T) {
	tl := toolList{Tools: []mcpTool{
		{Name: "read", Description: "Read.", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"p": map[string]any{"type": "string"}}, "required": []any{"p"}, "additionalProperties": false}},
		{Name: "write"},
	}}
	got := customTools("files", resolve.MCPServer{}, tl)
	if len(got) != 2 || got[0].Name != "files__read" || got[1].Name != "files__write" {
		t.Fatalf("names: %+v", got)
	}
	if got[1].Description != "Tool write of MCP server files." {
		t.Errorf("default description: %q", got[1].Description)
	}
	s := got[0].InputSchema
	if !slices.Equal(s.Required, []string{"p"}) || s.Properties["p"] == nil || s.ExtraFields["additionalProperties"] != false {
		t.Errorf("schema: %+v", s)
	}
	if got := customTools("files", resolve.MCPServer{AllowTools: []string{"write"}}, tl); len(got) != 1 || got[0].Name != "files__write" {
		t.Errorf("allowTools: %+v", got)
	}
}
