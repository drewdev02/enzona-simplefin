package enzona

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrAuthRejected indicates the IdP rejected the authorization code or refresh token.
var ErrAuthRejected = errors.New("enzona identity server rejected credentials")

// PKCE holds an OAuth2 Proof Key for Code Exchange verifier/challenge pair.
type PKCE struct {
	Verifier  string
	Challenge string
}

// GeneratePKCE creates a cryptographically random RFC 7636 S256 PKCE pair.
func GeneratePKCE() (PKCE, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return PKCE{}, fmt.Errorf("generate pkce: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(buf)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return PKCE{Verifier: verifier, Challenge: challenge}, nil
}

// TokenSet is the OAuth2 token payload returned by identity.enzona.net/oauth2/token.
type TokenSet struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	IDToken      string `json:"id_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
	ObtainedAt   int64  `json:"obtained_at,omitempty"`
}

// AuthorizeURL builds the interactive OAuth2 login URL for EnZona.
func AuthorizeURL(identityBase, clientID, redirectURI, scope string, pkce PKCE) string {
	u, _ := url.Parse(strings.TrimRight(identityBase, "/") + "/oauth2/authorize")
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("scope", scope)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", pkce.Challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String()
}

// ExtractAuthCode parses either a bare authorization code or a full redirect callback URL (?code=...).
func ExtractAuthCode(input string) (string, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return "", errors.New("empty callback input")
	}
	if strings.Contains(s, "://") || strings.Contains(s, "code=") {
		if !strings.Contains(s, "://") {
			s = "http://callback?" + strings.TrimPrefix(s, "?")
		}
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("parse callback url: %w", err)
		}
		if errParam := u.Query().Get("error"); errParam != "" {
			return "", fmt.Errorf("oauth error: %s", errParam)
		}
		code := strings.TrimSpace(u.Query().Get("code"))
		if code == "" {
			return "", errors.New("missing code query parameter in callback URL")
		}
		return code, nil
	}
	return s, nil
}

// UsernameFromIDToken extracts the unverified `sub` claim from an OIDC id_token JWT for display/endpoint routing.
func UsernameFromIDToken(idToken string) string {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	sub, _ := claims["sub"].(string)
	return strings.TrimSpace(sub)
}

// AuthClient handles OAuth2 code exchange and refresh against identity.enzona.net.
type AuthClient struct {
	IdentityBase string
	ClientID     string
	RedirectURI  string
	HTTP         *http.Client
}

func (a *AuthClient) ExchangeCode(ctx context.Context, code string, pkce PKCE) (TokenSet, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", a.ClientID)
	form.Set("code", code)
	form.Set("code_verifier", pkce.Verifier)
	form.Set("redirect_uri", a.RedirectURI)
	return a.tokenRequest(ctx, form)
}

func (a *AuthClient) Refresh(ctx context.Context, refreshToken string) (TokenSet, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", a.ClientID)
	form.Set("refresh_token", refreshToken)
	return a.tokenRequest(ctx, form)
}

func (a *AuthClient) tokenRequest(ctx context.Context, form url.Values) (TokenSet, error) {
	httpClient := a.HTTP
	if httpClient == nil {
		var err error
		httpClient, err = NewHTTPClient(HTTPOptions{})
		if err != nil {
			return TokenSet{}, err
		}
	}
	endpoint := strings.TrimRight(a.IdentityBase, "/") + "/oauth2/token"

	const maxAttempts = 2
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return TokenSet{}, ctx.Err()
			case <-timer.C:
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return TokenSet{}, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			// Retry safely only when failure happened before any HTTP request bytes were transmitted.
			if isPreRequestTimeout(err) && attempt < maxAttempts-1 {
				continue
			}
			return TokenSet{}, err
		}

		if resp.StatusCode != http.StatusOK {
			// Drain body without logging or surfacing raw IdP error payload that may echo code/verifier.
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			return TokenSet{}, fmt.Errorf("%w (HTTP %d)", ErrAuthRejected, resp.StatusCode)
		}

		var tokens TokenSet
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tokens)
		resp.Body.Close()
		if err != nil {
			return TokenSet{}, fmt.Errorf("decode token response: %w", err)
		}
		tokens.ObtainedAt = time.Now().UTC().Unix()
		return tokens, nil
	}

	return TokenSet{}, lastErr
}
