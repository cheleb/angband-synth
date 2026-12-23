package apiclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// LoginEnv names a login file in place of the default one (several logins, tests).
const LoginEnv = "ANGBAND_LOGIN"

// Login is what angband login saves: where the API is, how to trust and reach it, and the token. Mode 600: the
// token is the user's.
type Login struct {
	API       string    `json:"api"`
	CA        string    `json:"ca,omitempty"`      // PEM, when the API's certificate isn't signed by a public CA
	Address   string    `json:"address,omitempty"` // host:port dialed in place of the API's host
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	GitHub    string    `json:"github"`
}

// LoginPath is where the login is saved: $ANGBAND_LOGIN, else angband/login.json in the user's configuration
// directory.
func LoginPath() (string, error) {
	if p := os.Getenv(LoginEnv); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "angband", "login.json"), nil
}

// LoadLogin reads the saved login; nil if there is none.
func LoadLogin() (*Login, error) {
	p, err := LoginPath()
	if err != nil {
		return nil, nil // no configuration directory ($HOME unset): nowhere a login could be
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l Login
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("the login in %s: %w (angband login again)", p, err)
	}
	return &l, nil
}

// Save writes the login, readable by the user only.
func (l *Login) Save() error {
	p, err := LoginPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// RemoveLogin forgets the saved login; true if there was one.
func RemoveLogin() (bool, error) {
	p, err := LoginPath()
	if err != nil {
		return false, err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Client is a client for the login.
func (l *Login) Client(agentHeader string) (*Client, error) {
	return New(Options{URL: l.API, Token: l.Token, CA: []byte(l.CA), Address: l.Address, Agent: agentHeader})
}
