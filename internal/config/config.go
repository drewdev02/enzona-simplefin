package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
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
	ProxyURL     string
	ForceHTTP1   bool
	TLSTimeout   time.Duration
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

	tlsTimeout := 30 * time.Second
	if raw := strings.TrimSpace(os.Getenv("ENZONA_TLS_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			tlsTimeout = d
		} else if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			tlsTimeout = time.Duration(secs) * time.Second
		}
	}

	forceHTTP1 := strings.EqualFold(os.Getenv("ENZONA_HTTP1"), "1") ||
		strings.EqualFold(os.Getenv("ENZONA_HTTP1"), "true")

	return Config{
		APIBase:      envOr("ENZONA_API_BASE", DefaultAPIBase),
		IdentityBase: envOr("ENZONA_IDENTITY_BASE", DefaultIdentityBase),
		ClientID:     envOr("ENZONA_CLIENT_ID", DefaultClientID),
		RedirectURI:  envOr("ENZONA_REDIRECT_URI", DefaultRedirectURI),
		Scope:        envOr("ENZONA_SCOPE", DefaultScope),
		StatePath:    statePath,
		ProxyURL:     os.Getenv("ENZONA_PROXY"),
		ForceHTTP1:   forceHTTP1,
		TLSTimeout:   tlsTimeout,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
