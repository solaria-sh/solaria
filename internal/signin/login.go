package signin

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/solaria-sh/solaria/internal/api/v1alpha1"
)

// ClientMetadataURL is Solaria's client ID metadata document, served from
// site/static. Its URL is the client ID, so it must never move.
const ClientMetadataURL = "https://solaria.sh/oauth/client.json"

// ClientName is how Solaria names itself to authorization servers.
const ClientName = "Solaria"

// LoginOptions configures a sign-in.
type LoginOptions struct {
	// URL is the remote's URL.
	URL string
	// OAuth is what the remote declares.
	OAuth v1alpha1.RemoteOAuth
	// HTTP makes every request; nil means http.DefaultClient.
	HTTP *http.Client
	// Open opens the authorization URL in a browser. Nil, or an error,
	// leaves the printed URL for the person to open.
	Open func(url string) error
	// Out receives the authorization URL and progress.
	Out io.Writer
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (o *LoginOptions) client() *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	return http.DefaultClient
}

func (o *LoginOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// resourceMetadata is a server's OAuth protected resource metadata (RFC
// 9728).
type resourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported"`
}

// serverMetadata is an authorization server's metadata (RFC 8414, or
// OpenID Connect discovery).
type serverMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	RegistrationEndpoint              string   `json:"registration_endpoint"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	ClientIDMetadataDocumentSupported bool     `json:"client_id_metadata_document_supported"`
}

// tokenResponse is a token endpoint's answer.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

// Login signs in to the remote by the MCP authorization specification
// (2025-11-25): it finds the authorization server from the server's
// protected resource metadata, picks a client ID, and runs the
// authorization code grant with PKCE in the browser, receiving the code on
// a loopback redirect (RFC 8252).
func Login(ctx context.Context, o LoginOptions) (*Grant, error) {
	prm, challengeScope, err := discoverResource(ctx, &o)
	if err != nil {
		return nil, err
	}
	if len(prm.AuthorizationServers) == 0 {
		return nil, fmt.Errorf("%s: its protected resource metadata names no authorization server", o.URL)
	}
	issuer := prm.AuthorizationServers[0]
	as, err := discoverServer(ctx, &o, issuer)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(as.CodeChallengeMethodsSupported, "S256") {
		return nil, fmt.Errorf("authorization server %s doesn't advertise PKCE with S256, which MCP authorization requires", issuer)
	}
	resource := prm.Resource
	if resource == "" {
		resource = o.URL
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the sign-in redirect: %w", err)
	}
	defer func() { _ = ln.Close() }()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port)

	clientID, err := pickClient(ctx, &o, as, redirect)
	if err != nil {
		return nil, err
	}
	scopes := o.OAuth.Scopes
	if len(scopes) == 0 && challengeScope != "" {
		scopes = strings.Fields(challengeScope)
	}
	if len(scopes) == 0 {
		scopes = prm.ScopesSupported
	}

	verifier := randomString()
	sum := sha256.Sum256([]byte(verifier))
	state := randomString()
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"resource":              {resource},
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	authURL := as.AuthorizationEndpoint + sep(as.AuthorizationEndpoint) + q.Encode()

	codes := make(chan callback, 1)
	srv := &http.Server{Handler: callbackHandler(state, codes), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	if o.Out != nil {
		_, _ = fmt.Fprintf(o.Out, "Open this URL to sign in:\n\n  %s\n\n", authURL)
	}
	if o.Open != nil {
		_ = o.Open(authURL)
	}
	var cb callback
	select {
	case cb = <-codes:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for the sign-in: %w", ctx.Err())
	}
	if cb.err != "" {
		return nil, fmt.Errorf("the authorization server refused the sign-in: %s", cb.err)
	}

	tok, err := postToken(ctx, &o, as.TokenEndpoint, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {cb.code},
		"redirect_uri":  {redirect},
		"client_id":     {clientID},
		"code_verifier": {verifier},
		"resource":      {resource},
	})
	if err != nil {
		return nil, err
	}
	g := &Grant{
		ClientID:          clientID,
		TokenEndpointAuth: "none",
		TokenEndpoint:     as.TokenEndpoint,
		Issuer:            issuer,
		Resource:          resource,
		Scopes:            scopes,
	}
	g.apply(tok, o.now())
	return g, nil
}

// apply records a token response on the grant. A response without a
// refresh token keeps the one the grant has.
func (g *Grant) apply(t *tokenResponse, now time.Time) {
	g.AccessToken = t.AccessToken
	g.ExpiresAt = time.Time{}
	if t.ExpiresIn > 0 {
		g.ExpiresAt = now.Add(time.Duration(t.ExpiresIn) * time.Second).UTC().Truncate(time.Second)
	}
	if t.RefreshToken != "" {
		g.RefreshToken = t.RefreshToken
	}
	if t.Scope != "" {
		g.Scopes = strings.Fields(t.Scope)
	}
}

type callback struct{ code, err string }

func callbackHandler(state string, out chan<- callback) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "This sign-in link doesn't match the one Solaria started.", http.StatusBadRequest)
			return
		}
		cb := callback{code: q.Get("code")}
		if e := q.Get("error"); e != "" {
			cb.err = e
			if d := q.Get("error_description"); d != "" {
				cb.err += ": " + d
			}
		} else if cb.code == "" {
			cb.err = "the redirect carried no code"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		msg := "Signed in. You can close this tab and go back to the terminal."
		if cb.err != "" {
			msg = "The sign-in failed: " + cb.err
		}
		_, _ = fmt.Fprintf(w, "<!doctype html><title>Solaria</title><p>%s</p>\n", html.EscapeString(msg))
		select {
		case out <- cb:
		default:
		}
	})
}

// discoverResource finds the server's protected resource metadata: from
// the resource_metadata of the 401 it answers an unauthenticated request
// with, or else at the well-known URLs. It also returns the scope the
// challenge asks for, if any.
func discoverResource(ctx context.Context, o *LoginOptions) (*resourceMetadata, string, error) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"solaria","version":"0"}}}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.URL, bytes.NewReader(body))
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", o.URL, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("reach %s: %w", o.URL, err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()

	var candidates []string
	var scope string
	if resp.StatusCode == http.StatusUnauthorized {
		params := bearerParams(resp.Header.Values("WWW-Authenticate"))
		if m := params["resource_metadata"]; m != "" {
			candidates = append(candidates, m)
		}
		scope = params["scope"]
	}
	u, err := url.Parse(o.URL)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", o.URL, err)
	}
	if p := strings.TrimSuffix(u.Path, "/"); p != "" {
		candidates = append(candidates, u.Scheme+"://"+u.Host+"/.well-known/oauth-protected-resource"+p)
	}
	candidates = append(candidates, u.Scheme+"://"+u.Host+"/.well-known/oauth-protected-resource")
	for _, c := range candidates {
		var m resourceMetadata
		ok, err := getJSON(ctx, o, c, &m)
		if err != nil {
			return nil, "", err
		}
		if ok {
			return &m, scope, nil
		}
	}
	if resp.StatusCode != http.StatusUnauthorized {
		return nil, "", fmt.Errorf("%s answered %s without asking for a sign-in, and publishes no protected resource metadata; it may not use MCP OAuth", o.URL, resp.Status)
	}
	return nil, "", fmt.Errorf("%s asks for a sign-in but publishes no protected resource metadata", o.URL)
}

// discoverServer reads the authorization server's metadata from the
// well-known URLs MCP authorization lists, in order.
func discoverServer(ctx context.Context, o *LoginOptions, issuer string) (*serverMetadata, error) {
	u, err := url.Parse(issuer)
	if err != nil {
		return nil, fmt.Errorf("authorization server %q: %w", issuer, err)
	}
	base := u.Scheme + "://" + u.Host
	var candidates []string
	if p := strings.TrimSuffix(u.Path, "/"); p != "" {
		candidates = []string{
			base + "/.well-known/oauth-authorization-server" + p,
			base + "/.well-known/openid-configuration" + p,
			base + p + "/.well-known/openid-configuration",
		}
	} else {
		candidates = []string{base + "/.well-known/oauth-authorization-server", base + "/.well-known/openid-configuration"}
	}
	for _, c := range candidates {
		var m serverMetadata
		ok, err := getJSON(ctx, o, c, &m)
		if err != nil {
			return nil, err
		}
		if ok {
			if m.AuthorizationEndpoint == "" || m.TokenEndpoint == "" {
				return nil, fmt.Errorf("authorization server %s: its metadata lacks an authorization or token endpoint", issuer)
			}
			return &m, nil
		}
	}
	return nil, fmt.Errorf("authorization server %s publishes no metadata", issuer)
}

// pickClient returns the client ID: the remote's own, Solaria's client ID
// metadata document where the server accepts one, or one registered
// dynamically (RFC 7591).
func pickClient(ctx context.Context, o *LoginOptions, as *serverMetadata, redirect string) (string, error) {
	if o.OAuth.ClientID != "" {
		return o.OAuth.ClientID, nil
	}
	if as.ClientIDMetadataDocumentSupported {
		return ClientMetadataURL, nil
	}
	if as.RegistrationEndpoint == "" {
		return "", fmt.Errorf("authorization server %s takes neither client ID metadata documents nor dynamic registration; set oauth.clientId on the remote to a client registered with it", as.Issuer)
	}
	b, _ := json.Marshal(map[string]any{
		"client_name":                ClientName,
		"client_uri":                 "https://solaria.sh",
		"redirect_uris":              []string{redirect},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, as.RegistrationEndpoint, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("register a client with %s: %w", as.RegistrationEndpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		ClientID string `json:"client_id"`
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("register a client with %s: %s", as.RegistrationEndpoint, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.ClientID == "" {
		return "", fmt.Errorf("register a client with %s: no client_id in the answer", as.RegistrationEndpoint)
	}
	return out.ClientID, nil
}

// postToken calls the token endpoint as a public client.
func postToken(ctx context.Context, o *LoginOptions, endpoint string, form url.Values) (*tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("token endpoint %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var t tokenResponse
	derr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t)
	if resp.StatusCode/100 != 2 {
		if t.Error != "" {
			return nil, &TokenError{Endpoint: endpoint, Code: t.Error, Description: t.ErrorDesc}
		}
		return nil, fmt.Errorf("token endpoint %s: %s", endpoint, resp.Status)
	}
	if derr != nil || t.AccessToken == "" {
		return nil, fmt.Errorf("token endpoint %s: no access_token in the answer", endpoint)
	}
	return &t, nil
}

// TokenError is an OAuth error from a token endpoint, such as
// invalid_grant for a revoked or spent refresh token.
type TokenError struct {
	Endpoint, Code, Description string
}

func (e *TokenError) Error() string {
	msg := fmt.Sprintf("token endpoint %s: %s", e.Endpoint, e.Code)
	if e.Description != "" {
		msg += ": " + e.Description
	}
	return msg
}

// getJSON fetches a metadata document. A 404 or other client error means
// it isn't there.
func getJSON(ctx context.Context, o *LoginOptions, u string, v any) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, fmt.Errorf("%s: %w", u, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return false, fmt.Errorf("reach %s: %w", u, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 4 {
		return false, nil
	}
	if resp.StatusCode/100 != 2 {
		return false, fmt.Errorf("%s: %s", u, resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v); err != nil {
		return false, fmt.Errorf("%s: %w", u, err)
	}
	return true, nil
}

// bearerParams reads the auth-params of a Bearer challenge.
func bearerParams(headers []string) map[string]string {
	out := map[string]string{}
	for _, h := range headers {
		scheme, rest, _ := strings.Cut(strings.TrimSpace(h), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			continue
		}
		for rest != "" {
			rest = strings.TrimLeft(rest, " ,")
			k, after, ok := strings.Cut(rest, "=")
			if !ok {
				break
			}
			k = strings.TrimSpace(k)
			var v string
			if strings.HasPrefix(after, `"`) {
				end := strings.Index(after[1:], `"`)
				if end < 0 {
					v, rest = after[1:], ""
				} else {
					v, rest = after[1:end+1], after[end+2:]
				}
			} else {
				v, rest, _ = strings.Cut(after, ",")
				v = strings.TrimSpace(v)
			}
			out[strings.ToLower(k)] = v
		}
	}
	return out
}

func sep(endpoint string) string {
	if strings.Contains(endpoint, "?") {
		return "&"
	}
	return "?"
}

func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails: it crashes the program instead
	return base64.RawURLEncoding.EncodeToString(b)
}
