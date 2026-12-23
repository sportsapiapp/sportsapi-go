package sportsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Version is the SDK's version, sent in the User-Agent header.
const Version = "2.11.0"

// DefaultBaseURL is the API's base URL when neither WithBaseURL nor SPORTSAPI_BASE_URL is set.
const DefaultBaseURL = "https://api.sportsapi.app"

const (
	defaultTimeout    = 30 * time.Second
	defaultMaxRetries = 2
	maxRetryWait      = 60 * time.Second
	maxErrorBody      = 1 << 20
)

// Client calls the SportsAPI REST API and opens its WebSocket stream. It is safe for
// concurrent use.
//
// Every tag of the API is a service field (Fixtures, Teams, …) whose methods are its
// operations; Call reaches any operation by its Operation.
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	timeout    time.Duration
	maxRetries int
	userAgent  string
	backoff    func(attempt int) time.Duration

	services
}

// Option configures a Client.
type Option func(*Client)

// WithAPIKey sets the API key (default: SPORTSAPI_API_KEY).
func WithAPIKey(key string) Option { return func(c *Client) { c.apiKey = key } }

// WithBaseURL points the client at another deployment (default: SPORTSAPI_BASE_URL, else
// DefaultBaseURL).
func WithBaseURL(u string) Option {
	return func(c *Client) { c.baseURL = strings.TrimRight(u, "/") }
}

// WithHTTPClient replaces the http.Client used for every request (and the WebSocket handshake).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.httpClient = h } }

// WithTimeout limits each attempt of a call (default 30 s). Zero or less: only the context's.
func WithTimeout(d time.Duration) Option { return func(c *Client) { c.timeout = d } }

// WithMaxRetries sets how many times a call is retried (default 2; see the package doc).
func WithMaxRetries(n int) Option {
	return func(c *Client) { c.maxRetries = max(n, 0) }
}

// WithUserAgent prepends a product token to the User-Agent header (the CLI names itself here).
func WithUserAgent(product string) Option {
	return func(c *Client) { c.userAgent = product + " " + c.userAgent }
}

// withBackoff replaces the retry delay (tests).
func withBackoff(f func(attempt int) time.Duration) Option {
	return func(c *Client) { c.backoff = f }
}

// NewClient returns a client. Without WithAPIKey the key is read from SPORTSAPI_API_KEY; with
// neither, every call fails with ErrNoAPIKey.
func NewClient(opts ...Option) *Client {
	c := &Client{
		apiKey:     apiKeyFromEnv(),
		baseURL:    DefaultBaseURL,
		httpClient: http.DefaultClient,
		timeout:    defaultTimeout,
		maxRetries: defaultMaxRetries,
		userAgent:  "sportsapi-go/" + Version,
		backoff:    defaultBackoff,
	}
	if u := baseURLFromEnv(); u != "" {
		c.baseURL = strings.TrimRight(u, "/")
	}
	for _, o := range opts {
		o(c)
	}
	c.services = newServices(c)
	return c
}

// BaseURL returns the base URL the client calls.
func (c *Client) BaseURL() string { return c.baseURL }

// defaultBackoff is 0.5 s · 2ⁿ with ±25 % jitter.
func defaultBackoff(attempt int) time.Duration {
	base := float64(500*time.Millisecond) * float64(int(1)<<min(attempt, 6))
	return time.Duration(base * (0.75 + rand.Float64()*0.5))
}

// request is one call before it is sent.
type request struct {
	method string
	path   string
	query  url.Values
	body   any // sent as JSON when not nil
}

// do sends r with the retry rules and returns a 2xx answer, or an error.
func (c *Client) do(ctx context.Context, r request) (*RawResponse, error) {
	if c.apiKey == "" {
		return nil, ErrNoAPIKey
	}
	for attempt := 0; ; attempt++ {
		resp, err := c.attempt(ctx, r)
		if err == nil && resp.Status >= 200 && resp.Status <= 299 {
			return resp, nil
		}
		if err == nil {
			err = newAPIError(resp.Status, resp.Header, resp.Body)
		}
		wait, retry := c.retryWait(r.method, err, attempt)
		if !retry || ctx.Err() != nil {
			return nil, err
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, err
		case <-t.C:
		}
	}
}

// retryWait applies the retry rules (see the package doc): a 429 rate_limited or a 503 waits
// Retry-After (else the backoff) up to 60 s; a connection error or a timeout is retried on a GET only.
func (c *Client) retryWait(method string, err error, attempt int) (time.Duration, bool) {
	if attempt >= c.maxRetries {
		return 0, false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		retryable := apiErr.Status == http.StatusServiceUnavailable ||
			(apiErr.Status == http.StatusTooManyRequests && (apiErr.Code == "rate_limited" || apiErr.Code == ""))
		if !retryable {
			return 0, false
		}
		if apiErr.RetryAfter > 0 {
			if apiErr.RetryAfter > maxRetryWait {
				return 0, false
			}
			return apiErr.RetryAfter, true
		}
		return c.backoff(attempt), true
	}
	var ce *ConnectionError
	var te *TimeoutError
	if (errors.As(err, &ce) || errors.As(err, &te)) && method == http.MethodGet {
		return c.backoff(attempt), true
	}
	return 0, false
}

func (c *Client) attempt(ctx context.Context, r request) (*RawResponse, error) {
	actx := ctx
	if c.timeout > 0 {
		var cancel context.CancelFunc
		actx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	u := c.baseURL + r.path
	if len(r.query) > 0 {
		u += "?" + r.query.Encode()
	}
	var body io.Reader
	if r.body != nil {
		b, err := json.Marshal(r.body)
		if err != nil {
			return nil, fmt.Errorf("sportsapi: encoding the request body: %w", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(actx, r.method, u, body)
	if err != nil {
		return nil, fmt.Errorf("sportsapi: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hr, err := c.httpClient.Do(req)
	if err != nil {
		return nil, c.transportError(ctx, actx, err)
	}
	defer func() { _ = hr.Body.Close() }()
	reader := io.Reader(hr.Body)
	if hr.StatusCode < 200 || hr.StatusCode > 299 {
		reader = io.LimitReader(hr.Body, maxErrorBody)
	}
	b, err := io.ReadAll(reader)
	if err != nil {
		return nil, c.transportError(ctx, actx, err)
	}
	return &RawResponse{Status: hr.StatusCode, Header: hr.Header, Body: b}, nil
}

// transportError classifies a failure without an answer: the caller's own cancellation stays
// as it is, the attempt's deadline is a TimeoutError, anything else a ConnectionError.
func (c *Client) transportError(ctx, actx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(actx.Err(), context.DeadlineExceeded) {
		return &TimeoutError{Err: err}
	}
	return &ConnectionError{Err: err}
}
