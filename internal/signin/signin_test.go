package signin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
)

// fakeAuth is an MCP server and its authorization server.
type fakeAuth struct {
	srv  *httptest.Server
	cimd bool // accepts client ID metadata documents
	dcr  bool // takes dynamic registrations

	mu        sync.Mutex
	challenge string
	authorize url.Values // the last authorization request
	refresh   string     // the refresh token that works now
	refreshes atomic.Int32
	n         int
}

func newFakeAuth(t *testing.T, cimd, dcr bool) *fakeAuth {
	t.Helper()
	f := &fakeAuth{cimd: cimd, dcr: dcr}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp", scope="read write"`, f.srv.URL))
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"resource": f.srv.URL + "/mcp", "authorization_servers": []string{f.srv.URL + "/as"}})
	})
	mux.HandleFunc("GET /.well-known/oauth-authorization-server/as", func(w http.ResponseWriter, _ *http.Request) {
		m := map[string]any{
			"issuer":                                f.srv.URL + "/as",
			"authorization_endpoint":                f.srv.URL + "/as/authorize",
			"token_endpoint":                        f.srv.URL + "/as/token",
			"code_challenge_methods_supported":      []string{"S256"},
			"client_id_metadata_document_supported": f.cimd,
		}
		if f.dcr {
			m["registration_endpoint"] = f.srv.URL + "/as/register"
		}
		writeJSON(w, m)
	})
	mux.HandleFunc("POST /as/register", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["token_endpoint_auth_method"] != "none" {
			http.Error(w, "public clients only", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, map[string]any{"client_id": "registered-1"})
	})
	mux.HandleFunc("GET /as/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		f.authorize, f.challenge = q, q.Get("code_challenge")
		f.mu.Unlock()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=code-1&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /as/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		fail := func(code string) {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, map[string]any{"error": code})
		}
		if r.Form.Get("resource") != f.srv.URL+"/mcp" {
			fail("invalid_target")
			return
		}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "code-1" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
				fail("invalid_grant")
				return
			}
		case "refresh_token":
			if r.Form.Get("refresh_token") != f.refresh {
				fail("invalid_grant")
				return
			}
			f.refreshes.Add(1)
		default:
			fail("unsupported_grant_type")
			return
		}
		f.n++
		f.refresh = fmt.Sprintf("refresh-%d", f.n)
		writeJSON(w, map[string]any{"access_token": fmt.Sprintf("access-%d", f.n), "token_type": "Bearer", "expires_in": 3600, "refresh_token": f.refresh})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// browser follows the authorization URL to the loopback redirect, as a
// person's browser would.
func browser(u string) error {
	resp, err := http.Get(u) //nolint:noctx // a test's browser
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

var clock = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func login(t *testing.T, f *fakeAuth, oauth v1alpha1.RemoteOAuth) *Grant {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out strings.Builder
	g, err := Login(ctx, LoginOptions{URL: f.srv.URL + "/mcp", OAuth: oauth, Open: browser, Out: &out, Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), f.srv.URL+"/as/authorize?") {
		t.Errorf("the authorization URL isn't printed:\n%s", out.String())
	}
	return g
}

func TestLogin(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cimd, dcr bool
		oauth     v1alpha1.RemoteOAuth
		client    string
		scope     string
	}{
		{name: "configured client", cimd: true, dcr: true, oauth: v1alpha1.RemoteOAuth{ClientID: "mine", Scopes: []string{"read"}}, client: "mine", scope: "read"},
		{name: "metadata document", cimd: true, dcr: true, client: ClientMetadataURL, scope: "read write"},
		{name: "dynamic registration", dcr: true, client: "registered-1", scope: "read write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeAuth(t, tc.cimd, tc.dcr)
			g := login(t, f, tc.oauth)
			q := f.authorize
			if q.Get("code_challenge_method") != "S256" || q.Get("resource") != f.srv.URL+"/mcp" || q.Get("scope") != tc.scope || q.Get("client_id") != tc.client {
				t.Errorf("authorization request: %v", q)
			}
			if !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
				t.Errorf("redirect_uri %q isn't a loopback address", q.Get("redirect_uri"))
			}
			want := Grant{
				AccessToken: "access-1", ExpiresAt: clock.Add(time.Hour), RefreshToken: "refresh-1", ClientID: tc.client,
				TokenEndpointAuth: "none", TokenEndpoint: f.srv.URL + "/as/token", Issuer: f.srv.URL + "/as", Resource: f.srv.URL + "/mcp",
				Scopes: strings.Fields(tc.scope),
			}
			if fmt.Sprint(*g) != fmt.Sprint(want) {
				t.Errorf("grant:\n got %+v\nwant %+v", *g, want)
			}
		})
	}
}

func TestLoginWithoutClient(t *testing.T) {
	f := newFakeAuth(t, false, false)
	_, err := Login(context.Background(), LoginOptions{URL: f.srv.URL + "/mcp", Open: browser})
	if err == nil || !strings.Contains(err.Error(), "set oauth.clientId on the remote") {
		t.Fatalf("err = %v", err)
	}
}

func TestToken(t *testing.T) {
	f := newFakeAuth(t, true, false)
	g := login(t, f, v1alpha1.RemoteOAuth{})
	store := &Memory{}
	srvURL := f.srv.URL + "/mcp"
	if err := store.Put("dev", srvURL, g); err != nil {
		t.Fatal(err)
	}
	now := clock
	tokens := &Tokens{Store: store, Now: func() time.Time { return now }, LockDir: t.TempDir()}

	tok, err := tokens.Token(context.Background(), "dev", srvURL)
	if err != nil || tok != "access-1" {
		t.Fatalf("fresh token = %q, %v", tok, err)
	}

	// Within five minutes of its expiry, two runs at once refresh once.
	now = clock.Add(56 * time.Minute)
	var wg sync.WaitGroup
	got := make([]string, 2)
	for i := range got {
		wg.Go(func() {
			tok, err := tokens.Token(context.Background(), "dev", srvURL)
			if err != nil {
				t.Error(err)
			}
			got[i] = tok
		})
	}
	wg.Wait()
	if got[0] != "access-2" || got[1] != "access-2" || f.refreshes.Load() != 1 {
		t.Errorf("tokens %v after %d refreshes; want access-2 twice after 1", got, f.refreshes.Load())
	}
	stored, _ := store.Get("dev", srvURL)
	if stored.RefreshToken != "refresh-2" || !stored.ExpiresAt.Equal(now.Add(time.Hour).Truncate(time.Second)) {
		t.Errorf("stored grant: %+v", stored)
	}

	if _, err := tokens.Token(context.Background(), "prod", srvURL); err == nil || !strings.Contains(err.Error(), `Target "prod" isn't signed in`) {
		t.Errorf("err = %v", err)
	}

	// A spent refresh token fails with the server's error.
	stored.RefreshToken, stored.ExpiresAt = "refresh-1", now
	_ = store.Put("dev", srvURL, stored)
	_, err = tokens.Token(context.Background(), "dev", srvURL)
	var te *TokenError
	if !errors.As(err, &te) || te.Code != "invalid_grant" {
		t.Errorf("err = %v", err)
	}
}

func TestKeychain(t *testing.T) {
	keyring.MockInit()
	k := Keychain{}
	long := &Grant{AccessToken: strings.Repeat("a", 4500), RefreshToken: "r", ClientID: "c"}
	if err := k.Put("dev", "https://x/mcp", long); err != nil {
		t.Fatal(err)
	}
	got, err := k.Get("dev", "https://x/mcp")
	if err != nil || got.AccessToken != long.AccessToken {
		t.Fatalf("Get = %v, %v", got != nil, err)
	}
	if v, _ := keyring.Get(Service, "dev https://x/mcp"); v != chunkMarker+"3" {
		t.Errorf("entry = %q, want three chunks", v)
	}
	short := &Grant{AccessToken: "a"}
	if err := k.Put("dev", "https://x/mcp", short); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(Service, "dev https://x/mcp#1"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("a chunk outlived the long grant: %v", err)
	}
	if err := k.Delete("dev", "https://x/mcp"); err != nil {
		t.Fatal(err)
	}
	if g, err := k.Get("dev", "https://x/mcp"); g != nil || err != nil {
		t.Errorf("after Delete: %v, %v", g, err)
	}
	if err := k.Delete("dev", "https://x/mcp"); err != nil {
		t.Errorf("deleting nothing: %v", err)
	}
}

func TestBearerParams(t *testing.T) {
	got := bearerParams([]string{`Basic realm="x"`, `Bearer error="invalid_token", resource_metadata="https://a/b", scope="x y"`})
	if got["resource_metadata"] != "https://a/b" || got["scope"] != "x y" || got["error"] != "invalid_token" {
		t.Errorf("got %v", got)
	}
}

// TestClientMetadataDocument checks the document the site serves names
// itself as the client ID login presents.
func TestClientMetadataDocument(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "site", "static", "oauth", "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ClientID     string   `json:"client_id"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ClientID != ClientMetadataURL || doc.AuthMethod != "none" || !slices.Equal(doc.RedirectURIs, []string{"http://127.0.0.1/callback"}) {
		t.Errorf("client.json: %+v", doc)
	}
}
