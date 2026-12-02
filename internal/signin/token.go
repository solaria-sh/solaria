package signin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RefreshBefore is how long before its expiry an access token is
// refreshed, so a run doesn't start with one about to lapse.
const RefreshBefore = 5 * time.Minute

// NotSignedInError says a target has no sign-in for a server.
type NotSignedInError struct {
	Target, URL string
}

func (e *NotSignedInError) Error() string {
	return fmt.Sprintf("Target %q isn't signed in to %s", e.Target, e.URL)
}

// Tokens hands out access tokens from a Store, refreshing them first when
// they're about to expire.
type Tokens struct {
	Store Store
	// HTTP makes the refresh requests; nil means http.DefaultClient.
	HTTP *http.Client
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// LockDir holds the lock files that keep parallel refreshes apart;
	// empty means the user's cache directory.
	LockDir string
	// LockWait bounds how long Token waits for another refresh; zero
	// means 30 seconds.
	LockWait time.Duration
}

func (t *Tokens) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Fresh reports whether a grant's access token outlasts RefreshBefore. One
// whose expiry isn't known counts as fresh.
func (t *Tokens) Fresh(g *Grant) bool {
	return g.ExpiresAt.IsZero() || g.ExpiresAt.After(t.now().Add(RefreshBefore))
}

// Token returns a valid access token for the target's sign-in to the
// server. An access token about to expire is refreshed first, and the
// rotated refresh token is written back, under a lock so parallel runs
// don't spend the same refresh token twice.
func (t *Tokens) Token(ctx context.Context, target, serverURL string) (string, error) {
	g, err := t.Store.Get(target, serverURL)
	if err != nil {
		return "", err
	}
	if g == nil {
		return "", &NotSignedInError{Target: target, URL: serverURL}
	}
	if t.Fresh(g) {
		return g.AccessToken, nil
	}
	unlock, err := t.lock(target, serverURL)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another process may have refreshed while this one waited.
	if g, err = t.Store.Get(target, serverURL); err != nil {
		return "", err
	}
	if g == nil {
		return "", &NotSignedInError{Target: target, URL: serverURL}
	}
	if t.Fresh(g) {
		return g.AccessToken, nil
	}
	if err := t.Refresh(ctx, g); err != nil {
		return "", err
	}
	if err := t.Store.Put(target, serverURL, g); err != nil {
		return "", err
	}
	return g.AccessToken, nil
}

// Refresh exchanges the grant's refresh token for a new access token, in
// place.
func (t *Tokens) Refresh(ctx context.Context, g *Grant) error {
	if g.RefreshToken == "" {
		return errors.New("the access token has expired and the server gave no refresh token; sign in again")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {g.RefreshToken},
		"client_id":     {g.ClientID},
		"resource":      {g.Resource},
	}
	if len(g.Scopes) > 0 {
		form.Set("scope", strings.Join(g.Scopes, " "))
	}
	o := &LoginOptions{HTTP: t.HTTP}
	tok, err := postToken(ctx, o, g.TokenEndpoint, form)
	if err != nil {
		return fmt.Errorf("refresh the access token: %w", err)
	}
	g.apply(tok, t.now())
	return nil
}

// lock takes a lock file for one grant, waiting for another holder. A
// lock older than a minute is left over from a process that died, and is
// taken over.
func (t *Tokens) lock(target, serverURL string) (func(), error) {
	dir := t.LockDir
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, fmt.Errorf("find a folder for sign-in locks: %w", err)
		}
		dir = filepath.Join(cache, "solaria", "signin")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(account(target, serverURL)))
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+".lock")
	wait := t.LockWait
	if wait == 0 {
		wait = 30 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if info, serr := os.Stat(path); serr == nil && time.Since(info.ModTime()) > time.Minute {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another process is refreshing the sign-in (lock %s); try again", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
