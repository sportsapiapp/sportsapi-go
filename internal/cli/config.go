package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/zalando/go-keyring"
)

const (
	keyringService = "sportsapi"
	keyringUser    = "api-key"
)

// fileConfig is ~/.config/sportsapi/config.json (0600). The API key is kept here only when the
// OS keychain is unavailable or login --no-keychain was given.
type fileConfig struct {
	BaseURL string `json:"base_url,omitempty"`
	APIKey  string `json:"api_key,omitempty"`
}

// Keyring is the OS keychain (macOS Keychain, Windows Credential Manager, Secret Service).
type Keyring interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

type osKeyring struct{}

func (osKeyring) Get(s, u string) (string, error) { return keyring.Get(s, u) }
func (osKeyring) Set(s, u, v string) error        { return keyring.Set(s, u, v) }
func (osKeyring) Delete(s, u string) error        { return keyring.Delete(s, u) }

func (a *App) configPath() string { return filepath.Join(a.ConfigDir, "config.json") }

func (a *App) loadConfig() (fileConfig, error) {
	var c fileConfig
	b, err := os.ReadFile(a.configPath())
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", a.configPath(), err)
	}
	return c, nil
}

func (a *App) saveConfig(c fileConfig) error {
	if err := os.MkdirAll(a.ConfigDir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := a.configPath() + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, a.configPath())
}

// apiKey resolves the key: --api-key, SPORTSAPI_API_KEY, the keychain, the config file.
func (a *App) apiKey() (key, source string) {
	if a.flags.apiKey != "" {
		return a.flags.apiKey, "--api-key"
	}
	if k := a.Env("SPORTSAPI_API_KEY"); k != "" {
		return k, "SPORTSAPI_API_KEY"
	}
	if k, err := a.Keyring.Get(keyringService, keyringUser); err == nil && k != "" {
		return k, "OS keychain"
	}
	if c, err := a.loadConfig(); err == nil && c.APIKey != "" {
		return c.APIKey, "config file"
	}
	return "", ""
}

// baseURL resolves the base URL: --base-url, SPORTSAPI_BASE_URL, the config file, the default.
func (a *App) baseURL() string {
	if a.flags.baseURL != "" {
		return a.flags.baseURL
	}
	if u := a.Env("SPORTSAPI_BASE_URL"); u != "" {
		return u
	}
	if c, err := a.loadConfig(); err == nil && c.BaseURL != "" {
		return c.BaseURL
	}
	return ""
}
