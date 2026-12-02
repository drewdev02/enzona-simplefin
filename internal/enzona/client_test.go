package enzona

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memTokenProvider struct {
	mu     sync.Mutex
	tokens TokenSet
}

func (m *memTokenProvider) GetTokens() (TokenSet, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tokens, m.tokens.AccessToken != ""
}

func (m *memTokenProvider) SaveTokens(t TokenSet) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens = t
	return nil
}

func TestClientRefreshesOn401AndRetriesTransient500(t *testing.T) {
	var cardCalls atomic.Int32
	var activityCalls atomic.Int32
	var refreshCalls atomic.Int32

	idToken := makeFakeJWT(map[string]any{"sub": "andrew"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth2/token":
			refreshCalls.Add(1)
			_ = json.NewEncoder(w).Encode(TokenSet{
				AccessToken:  "fresh-access",
				RefreshToken: "fresh-refresh",
				ExpiresIn:    3600,
			})
		case "/coremz/1.0.2/card/username/andrew":
			n := cardCalls.Add(1)
			if n == 1 || r.Header.Get("Authorization") != "Bearer fresh-access" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"card":[{"funding_source_uuid":"card-1","last4":"5800","bank_name":"BANDEC","bank_code":"06","currency":"cup","primary_source":"true"}]}`))
		case "/coremz/1.0.2/api/balance/lastOperations/card-1":
			if activityCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"fault":{"code":"303001"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"operation":[],"currency":"cup","balance":100.00,"balance_available":100.00,"fault":null}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tp := &memTokenProvider{tokens: TokenSet{
		AccessToken:  "stale-access",
		RefreshToken: "old-refresh",
		IDToken:      idToken,
	}}
	auth := &AuthClient{IdentityBase: srv.URL, ClientID: "cid", RedirectURI: "http://apk-callback", HTTP: srv.Client()}
	client := NewClient(srv.URL, auth, tp)
	client.HTTP = srv.Client()
	client.RetryDelay = time.Millisecond

	cards, err := client.GetCards(context.Background(), "andrew")
	if err != nil {
		t.Fatalf("GetCards failed: %v", err)
	}
	if len(cards) != 1 || cards[0].ID != "card-1" || !cards[0].IsPrimary {
		t.Fatalf("unexpected cards: %+v", cards)
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("refreshCalls=%d, want 1", refreshCalls.Load())
	}

	act, err := client.GetCardActivity(context.Background(), "card-1")
	if err != nil {
		t.Fatalf("GetCardActivity failed: %v", err)
	}
	if act.BalanceMinor == nil || *act.BalanceMinor != 10000 {
		t.Fatalf("balance=%v, want 10000", act.BalanceMinor)
	}
	if activityCalls.Load() != 2 {
		t.Fatalf("activityCalls=%d, want 2", activityCalls.Load())
	}

	// Ensure errors do not leak raw backend bodies.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"secret_personal_data":"123456789"}`))
	}))
	defer badSrv.Close()
	client.APIBase = badSrv.URL
	_, err = client.GetCardActivity(context.Background(), "card-1")
	if err == nil || strings.Contains(err.Error(), "secret_personal_data") {
		t.Fatalf("error leaked body or was nil: %v", err)
	}
}

func makeFakeJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	raw, _ := json.Marshal(claims)
	pl := base64.RawURLEncoding.EncodeToString(raw)
	return hdr + "." + pl + ".sig"
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestNewHTTPClientOptionsAndExchangeRetryOnTLSTimeout(t *testing.T) {
	c, err := NewHTTPClient(HTTPOptions{
		ProxyURL:            "socks5://127.0.0.1:1080",
		ForceHTTP1:          true,
		TLSHandshakeTimeout: 45 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	tr := c.Transport.(*http.Transport)
	if tr.TLSHandshakeTimeout != 45*time.Second {
		t.Fatalf("TLSHandshakeTimeout=%v, want 45s", tr.TLSHandshakeTimeout)
	}
	if tr.ForceAttemptHTTP2 {
		t.Fatal("expected ForceAttemptHTTP2=false when ForceHTTP1=true")
	}

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(TokenSet{
			AccessToken:  "ok-access",
			RefreshToken: "ok-refresh",
			ExpiresIn:    3600,
		})
	}))
	defer srv.Close()

	retryClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if attempts.Add(1) == 1 {
				return nil, errors.New("net/http: TLS handshake timeout")
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}
	auth := &AuthClient{
		IdentityBase: srv.URL,
		ClientID:     "cid",
		RedirectURI:  "http://apk-callback",
		HTTP:         retryClient,
	}
	toks, err := auth.ExchangeCode(context.Background(), "code123", PKCE{Verifier: "v"})
	if err != nil {
		t.Fatalf("ExchangeCode failed after TLS timeout retry: %v", err)
	}
	if toks.AccessToken != "ok-access" || attempts.Load() != 2 {
		t.Fatalf("unexpected result toks=%+v attempts=%d", toks, attempts.Load())
	}
}
