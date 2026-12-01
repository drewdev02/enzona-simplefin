package config

import (
	"os"
	"path/filepath"
)

const (
	DefaultAPIBase      = "https://api.enzona.net"
	DefaultIdentityBase = "https://identity.enzona.net"
	DefaultClientID     = "ofr3Wz9nnfZaFd18OewdZYvuTaEa"
	DefaultRedirectURI  = "http://apk-callback"
	DefaultScope        = "openid"
	DefaultListenAddr   = "127.0.0.1:8080"
)

// Config holds runtime settings for the CLI and SimpleFIN server.
type Config struct {
	APIBase      string
	IdentityBase string
	ClientID     string
	RedirectURI  string
	Scope        string
	StatePath    string
}

// Default returns a Config populated with defaults and optional environment overrides.
func Default() Config {
	statePath := os.Getenv("ENZONA_SIMPLEFIN_STATE")
	if statePath == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			statePath = ".enzona-simplefin-state.json"
		} else {
			statePath = filepath.Join(home, ".config", "enzona-simplefin", "state.json")
		}
	}

	return Config{
		APIBase:      envOr("ENZONA_API_BASE", DefaultAPIBase),
		IdentityBase: envOr("ENZONA_IDENTITY_BASE", DefaultIdentityBase),
		ClientID:     envOr("ENZONA_CLIENT_ID", DefaultClientID),
		RedirectURI:  envOr("ENZONA_REDIRECT_URI", DefaultRedirectURI),
		Scope:        envOr("ENZONA_SCOPE", DefaultScope),
		StatePath:    statePath,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
