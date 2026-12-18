package blizzard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// ErrNotFound is returned when the API answers 404.
var ErrNotFound = errors.New("blizzard api: not found")

// DefaultRequestInterval keeps the client under the documented limit of
// 100 requests per second.
const DefaultRequestInterval = 10 * time.Millisecond

// Options configures a Client.
type Options struct {
	Region string // eu, us, kr, tw
	// BaseURL overrides https://{region}.api.blizzard.com (used in tests).
	BaseURL         string
	RequestInterval time.Duration
}

// Client performs authenticated, throttled GET requests against the API.
type Client struct {
	http     *http.Client
	tokens   *TokenSource
	baseURL  string
	region   string
	throttle *throttle
}

// NewClient creates an API client for one region.
func NewClient(httpClient *http.Client, tokens *TokenSource, opts Options) *Client {
	base := opts.BaseURL
	if base == "" {
		base = fmt.Sprintf("https://%s.api.blizzard.com", opts.Region)
	}
	interval := opts.RequestInterval
	if interval == 0 {
		interval = DefaultRequestInterval
	}
	return &Client{
		http:     httpClient,
		tokens:   tokens,
		baseURL:  base,
		region:   opts.Region,
		throttle: newThrottle(interval),
	}
}

// namespace builds a namespace such as "dynamic-forever-eu".
func (c *Client) namespace(kind string) string {
	return fmt.Sprintf("%s-forever-%s", kind, c.region)
}

// getJSON fetches path and decodes the JSON body into out. It returns the
// Last-Modified time of the response, or the zero time when absent.
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) (time.Time, error) {
	resp, err := c.do(ctx, path, query)
	if err != nil {
		return time.Time{}, err
	}
	defer resp.Body.Close()

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return time.Time{}, fmt.Errorf("decode %s: %w", path, err)
	}
	modified, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	return modified, nil
}

// do sends the request, retrying once with a fresh token on 401.
func (c *Client) do(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		resp, err := c.send(ctx, path, query)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.StatusCode == http.StatusOK:
			return resp, nil
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0:
			resp.Body.Close()
			c.tokens.invalidate()
			continue
		case resp.StatusCode == http.StatusNotFound:
			resp.Body.Close()
			return nil, fmt.Errorf("GET %s: %w", path, ErrNotFound)
		default:
			resp.Body.Close()
			return nil, fmt.Errorf("GET %s: unexpected status %s", path, resp.Status)
		}
	}
}

func (c *Client) send(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	if err := c.throttle.wait(ctx); err != nil {
		return nil, err
	}
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+query.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("build request %s: %w", path, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", path, err)
	}
	return resp, nil
}

// throttle spaces requests at least interval apart.
type throttle struct {
	interval time.Duration
	mu       sync.Mutex
	next     time.Time
}

func newThrottle(interval time.Duration) *throttle {
	return &throttle{interval: interval}
}

func (t *throttle) wait(ctx context.Context) error {
	t.mu.Lock()
	now := time.Now()
	start := t.next
	if start.Before(now) {
		start = now
	}
	t.next = start.Add(t.interval)
	t.mu.Unlock()

	delay := time.Until(start)
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
