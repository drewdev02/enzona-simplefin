package enzona

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TokenProvider supplies and persists EnZona OAuth2 tokens for the API client.
type TokenProvider interface {
	GetTokens() (TokenSet, bool)
	SaveTokens(tokens TokenSet) error
}

// Client talks to api.enzona.net using Bearer auth, automatic single-flight refresh, and transient 500 retries.
type Client struct {
	APIBase    string
	Auth       *AuthClient
	Tokens     TokenProvider
	HTTP       *http.Client
	Location   *time.Location
	RetryDelay time.Duration

	refreshMu sync.Mutex
}

// NewClient constructs a Client with safe defaults (30s TLS handshake, 60s request timeout, and America/Havana location).
func NewClient(apiBase string, auth *AuthClient, tokens TokenProvider) *Client {
	loc, err := time.LoadLocation("America/Havana")
	if err != nil {
		loc = time.FixedZone("CST", -5*3600)
	}
	httpClient, _ := NewHTTPClient(HTTPOptions{})
	return &Client{
		APIBase:    strings.TrimRight(apiBase, "/"),
		Auth:       auth,
		Tokens:     tokens,
		HTTP:       httpClient,
		Location:   loc,
		RetryDelay: 350 * time.Millisecond,
	}
}

// GetCards fetches the user's linked EnZona cards sorted for display.
func (c *Client) GetCards(ctx context.Context, username string) ([]BankCard, error) {
	if username == "" {
		return nil, errors.New("missing username from id_token")
	}
	body, err := c.getWithAuth(ctx, "/coremz/1.0.2/card/username/"+username, 2)
	if err != nil {
		return nil, err
	}
	var env CardsEnvelopeDto
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode cards response: %w", err)
	}
	cards := make([]BankCard, 0, len(env.Card))
	for _, dto := range env.Card {
		if card, ok := dto.ToDomain(); ok {
			cards = append(cards, card)
		}
	}
	SortCardsForDisplay(cards)
	if len(env.Card) > 0 && len(cards) == 0 {
		return nil, errors.New("all cards in response were malformed")
	}
	return cards, nil
}

// GetCardActivity fetches balance and recent operations for one card, retrying transient 500s.
func (c *Client) GetCardActivity(ctx context.Context, fundingSourceUUID string) (CardActivity, error) {
	if fundingSourceUUID == "" {
		return CardActivity{}, errors.New("missing funding_source_uuid")
	}
	body, err := c.getWithAuth(ctx, "/coremz/1.0.2/api/balance/lastOperations/"+fundingSourceUUID, 3)
	if err != nil {
		return CardActivity{}, err
	}
	var dto CardActivityDto
	if err := json.Unmarshal(body, &dto); err != nil {
		return CardActivity{}, fmt.Errorf("decode card activity: %w", err)
	}
	if hasFault(dto.Fault) {
		return CardActivity{}, errors.New("enzona backend returned a fault payload")
	}
	return dto.ToDomain(c.Location), nil
}

func (c *Client) getWithAuth(ctx context.Context, path string, maxAttempts int) ([]byte, error) {
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	tokens, ok := c.Tokens.GetTokens()
	if !ok || tokens.AccessToken == "" {
		return nil, ErrAuthRejected
	}

	refreshedOnce := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			delay := c.RetryDelay * time.Duration(1<<(attempt-1))
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.APIBase+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)

		resp, err := c.HTTP.Do(req)
		if err != nil {
			if attempt == maxAttempts-1 {
				return nil, err
			}
			continue
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized && !refreshedOnce {
			refreshedOnce = true
			newTokens, err := c.refreshTokens(ctx, tokens.AccessToken)
			if err != nil {
				return nil, err
			}
			tokens = newTokens
			attempt-- // Retry immediately with fresh token without burning transient-500 budget.
			continue
		}

		if resp.StatusCode >= 500 && resp.StatusCode < 600 && attempt < maxAttempts-1 {
			continue
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			// Omit response body so personal data never leaks into error messages or logs.
			return nil, fmt.Errorf("enzona HTTP %d", resp.StatusCode)
		}
		if readErr != nil {
			return nil, readErr
		}
		return body, nil
	}

	return nil, errors.New("enzona request exhausted retries")
}

func (c *Client) refreshTokens(ctx context.Context, failedAccessToken string) (TokenSet, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	current, ok := c.Tokens.GetTokens()
	if !ok {
		return TokenSet{}, ErrAuthRejected
	}
	// Another goroutine already refreshed the access token while we waited for the lock.
	if current.AccessToken != "" && current.AccessToken != failedAccessToken {
		return current, nil
	}
	if current.RefreshToken == "" {
		return TokenSet{}, ErrAuthRejected
	}
	updated, err := c.Auth.Refresh(ctx, current.RefreshToken)
	if err != nil {
		return TokenSet{}, err
	}
	// Preserve id_token if the refresh response omits it so username remains known.
	if updated.IDToken == "" {
		updated.IDToken = current.IDToken
	}
	if err := c.Tokens.SaveTokens(updated); err != nil {
		return TokenSet{}, err
	}
	return updated, nil
}
