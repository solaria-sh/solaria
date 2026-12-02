// Package signin signs a target in to remote MCP servers with MCP OAuth
// and keeps each target's tokens in the OS keychain (ADR 0025).
package signin

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

// Grant is a target's sign-in to one MCP server: what a run or a host
// needs to call the server and refresh its access token.
type Grant struct {
	AccessToken  string    `json:"accessToken"`
	ExpiresAt    time.Time `json:"expiresAt,omitzero"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	ClientID     string    `json:"clientId"`
	// TokenEndpointAuth is how the client authenticates at the token
	// endpoint; Solaria's clients are public, so it's "none".
	TokenEndpointAuth string   `json:"tokenEndpointAuth"`
	TokenEndpoint     string   `json:"tokenEndpoint"`
	Issuer            string   `json:"issuer"`
	Resource          string   `json:"resource"`
	Scopes            []string `json:"scopes,omitempty"`
}

// Store keeps grants by target and server URL.
type Store interface {
	// Get returns the grant, or nil when the target hasn't signed in.
	Get(target, url string) (*Grant, error)
	Put(target, url string, g *Grant) error
	// Delete removes the grant; one that isn't there is no error.
	Delete(target, url string) error
}

// Service is the keychain service Solaria's entries use.
const Service = "solaria.sh/mcp-oauth"

// account is a grant's keychain account: the target and the server URL.
func account(target, url string) string { return target + " " + url }

// chunkSize bounds one keychain entry. Windows' Credential Manager holds
// 2560 bytes per entry and macOS's security command a few thousand, so a
// longer grant is split across entries.
const chunkSize = 2000

const chunkMarker = "solaria-chunks:"

// Keychain is the OS keychain: Keychain on macOS, Credential Manager on
// Windows, Secret Service on Linux.
type Keychain struct{}

// Get reads a grant.
func (Keychain) Get(target, url string) (*Grant, error) {
	acct := account(target, url)
	v, err := keyring.Get(Service, acct)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, keychainError("read", err)
	}
	if n, ok := strings.CutPrefix(v, chunkMarker); ok {
		count, err := strconv.Atoi(n)
		if err != nil {
			return nil, fmt.Errorf("keychain entry %q: bad chunk count %q", acct, n)
		}
		var b strings.Builder
		for i := range count {
			part, err := keyring.Get(Service, acct+"#"+strconv.Itoa(i+1))
			if err != nil {
				return nil, keychainError("read", err)
			}
			b.WriteString(part)
		}
		v = b.String()
	}
	return decode(acct, v)
}

// Put writes a grant, splitting it when it's long.
func (k Keychain) Put(target, url string, g *Grant) error {
	acct := account(target, url)
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	if err := k.deleteChunks(acct); err != nil {
		return err
	}
	v := string(b)
	if len(v) <= chunkSize {
		return keychainError("write", keyring.Set(Service, acct, v))
	}
	n := 0
	for start := 0; start < len(v); start += chunkSize {
		n++
		end := min(start+chunkSize, len(v))
		if err := keyring.Set(Service, acct+"#"+strconv.Itoa(n), v[start:end]); err != nil {
			return keychainError("write", err)
		}
	}
	return keychainError("write", keyring.Set(Service, acct, chunkMarker+strconv.Itoa(n)))
}

// Delete removes a grant and its chunks.
func (k Keychain) Delete(target, url string) error {
	acct := account(target, url)
	if err := k.deleteChunks(acct); err != nil {
		return err
	}
	if err := keyring.Delete(Service, acct); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return keychainError("delete", err)
	}
	return nil
}

func (Keychain) deleteChunks(acct string) error {
	v, err := keyring.Get(Service, acct)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	if err != nil {
		return keychainError("read", err)
	}
	n, ok := strings.CutPrefix(v, chunkMarker)
	if !ok {
		return nil
	}
	count, _ := strconv.Atoi(n)
	for i := range count {
		if err := keyring.Delete(Service, acct+"#"+strconv.Itoa(i+1)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return keychainError("delete", err)
		}
	}
	return nil
}

func keychainError(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s the OS keychain: %w; signing in needs one (Keychain, Credential Manager or Secret Service)", op, err)
}

func decode(acct, v string) (*Grant, error) {
	var g Grant
	if err := json.Unmarshal([]byte(v), &g); err != nil {
		return nil, fmt.Errorf("keychain entry %q: %w", acct, err)
	}
	return &g, nil
}

// Memory is a Store in memory, for tests.
type Memory struct {
	mu     sync.Mutex
	grants map[string]Grant
}

// Get returns a copy of the grant.
func (m *Memory) Get(target, url string) (*Grant, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[account(target, url)]
	if !ok {
		return nil, nil
	}
	return &g, nil
}

// Put keeps a copy of the grant.
func (m *Memory) Put(target, url string, g *Grant) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.grants == nil {
		m.grants = map[string]Grant{}
	}
	m.grants[account(target, url)] = *g
	return nil
}

// Delete forgets the grant.
func (m *Memory) Delete(target, url string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.grants, account(target, url))
	return nil
}
