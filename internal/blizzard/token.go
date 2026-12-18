// Package blizzard is a small client for the parts of the Battle.net Game
// Data API this tool needs: OAuth client credentials, WoW Forever auction
// house dumps and item lookups.
package blizzard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// DefaultTokenURL is the Battle.net OAuth endpoint for all regions except CN.
const DefaultTokenURL = "https://oauth.battle.net/token"

// tokenRefreshMargin renews a token slightly before it actually expires.
const tokenRefreshMargin = time.Minute

// TokenSource fetches and caches OAuth access tokens using the client
// credentials flow.
type TokenSource struct {
	clientID     string
	clientSecret string
	tokenURL     string
	http         *http.Client
	now          func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

// NewTokenSource creates a token source. An empty tokenURL uses DefaultTokenURL.
func NewTokenSource(httpClient *http.Client, tokenURL, clientID, clientSecret string) *TokenSource {
	if tokenURL == "" {
		tokenURL = DefaultTokenURL
	}
	return &TokenSource{
		clientID:     clientID,
		clientSecret: clientSecret,
		tokenURL:     tokenURL,
		http:         httpClient,
		now:          time.Now,
	}
}

// Token returns a valid access token, requesting a new one when needed.
func (ts *TokenSource) Token(ctx context.Context) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.token != "" && ts.now().Before(ts.expires) {
		return ts.token, nil
	}

	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build token request: %w", err)
	}
	req.SetBasicAuth(ts.clientID, ts.clientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := ts.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("request token: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("request token: unexpected status %s (check your client ID and secret)", resp.Status)
	}

	var body struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("decode token: %w", err)
	}
	if body.AccessToken == "" {
		return "", fmt.Errorf("decode token: response has no access_token")
	}

	ts.token = body.AccessToken
	ts.expires = ts.now().Add(time.Duration(body.ExpiresIn)*time.Second - tokenRefreshMargin)
	return ts.token, nil
}

// invalidate drops the cached token so the next call fetches a fresh one.
func (ts *TokenSource) invalidate() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.token = ""
}
