package enzona

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPOptions configures the HTTP transport used to communicate with EnZona hosts.
type HTTPOptions struct {
	ProxyURL            string
	ForceHTTP1          bool
	TLSHandshakeTimeout time.Duration
	RequestTimeout      time.Duration
}

// NewHTTPClient creates an http.Client tuned for EnZona's slow/high-latency backend.
// Go's http.DefaultTransport hardcodes a 10s TLSHandshakeTimeout, which frequently trips
// against identity.enzona.net; this defaults to 30s TLS handshake and 60s request timeout.
func NewHTTPClient(opts HTTPOptions) (*http.Client, error) {
	tlsTimeout := opts.TLSHandshakeTimeout
	if tlsTimeout <= 0 {
		tlsTimeout = 30 * time.Second
	}
	reqTimeout := opts.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = 60 * time.Second
	}

	proxyFn := http.ProxyFromEnvironment
	if raw := strings.TrimSpace(opts.ProxyURL); raw != "" {
		parsed, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		proxyFn = http.ProxyURL(parsed)
	}

	tr := &http.Transport{
		Proxy: proxyFn,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     !opts.ForceHTTP1,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   tlsTimeout,
		ResponseHeaderTimeout: reqTimeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if opts.ForceHTTP1 {
		tr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
	}

	return &http.Client{
		Timeout:   reqTimeout,
		Transport: tr,
	}, nil
}

func isPreRequestTimeout(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "TLS handshake timeout") ||
		strings.Contains(msg, "dial tcp")
}
