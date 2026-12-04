package sportsapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Sentinels matched by errors.Is against an *APIError of that status.
var (
	ErrBadRequest   = errors.New("sportsapi: bad request")  // 400
	ErrUnauthorized = errors.New("sportsapi: unauthorized") // 401
	// ErrPaymentRequired: 402 free_trial_ended — the account's Free trial ended; every key answers
	// it until a plan is bought (APIError.UpgradeURL links the plans).
	ErrPaymentRequired = errors.New("sportsapi: payment required") // 402
	ErrForbidden       = errors.New("sportsapi: forbidden")        // 403
	ErrNotFound        = errors.New("sportsapi: not found")        // 404
	ErrRateLimited     = errors.New("sportsapi: rate limited")     // 429
	ErrUnavailable     = errors.New("sportsapi: unavailable")      // 503
	ErrServer          = errors.New("sportsapi: server error")     // other 5xx
	ErrNoAPIKey        = errors.New("sportsapi: no API key (pass WithAPIKey or set SPORTSAPI_API_KEY)")
)

// APIError is an answer with a non-2xx status. Code, Message and UpgradeURL come from the body's
// { "error": { "code", "message", "upgradeUrl" } }.
type APIError struct {
	Status  int
	Code    string
	Message string
	// UpgradeURL links the plans (402 free_trial_ended, 403 endpoint_not_in_plan, 429); "" when absent.
	UpgradeURL string
	// RetryAfter is the Retry-After header (zero when absent).
	RetryAfter time.Duration
	// Header holds the answer's headers (RateLimit-Limit, RateLimit-Remaining, RateLimit-Reset, …).
	Header http.Header
	// Body is the raw answer (at most 1 MiB).
	Body []byte
}

func (e *APIError) Error() string {
	s := fmt.Sprintf("sportsapi: HTTP %d", e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// Is matches the status sentinels.
func (e *APIError) Is(target error) bool {
	switch target {
	case ErrBadRequest:
		return e.Status == http.StatusBadRequest
	case ErrUnauthorized:
		return e.Status == http.StatusUnauthorized
	case ErrPaymentRequired:
		return e.Status == http.StatusPaymentRequired
	case ErrForbidden:
		return e.Status == http.StatusForbidden
	case ErrNotFound:
		return e.Status == http.StatusNotFound
	case ErrRateLimited:
		return e.Status == http.StatusTooManyRequests
	case ErrUnavailable:
		return e.Status == http.StatusServiceUnavailable
	case ErrServer:
		return e.Status >= 500 && e.Status != http.StatusServiceUnavailable
	}
	return false
}

func newAPIError(status int, h http.Header, body []byte) *APIError {
	e := &APIError{Status: status, Header: h, Body: body}
	var env struct {
		Error struct {
			Code       string `json:"code"`
			Message    string `json:"message"`
			UpgradeURL string `json:"upgradeUrl"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil {
		e.Code, e.Message, e.UpgradeURL = env.Error.Code, env.Error.Message, env.Error.UpgradeURL
	}
	if e.Message == "" {
		e.Message = http.StatusText(status)
	}
	e.RetryAfter = parseRetryAfter(h.Get("Retry-After"), time.Now())

	return e
}

// parseRetryAfter reads a Retry-After header: delay-seconds or an HTTP-date (RFC 9110); zero
// when absent, invalid or already past.
func parseRetryAfter(s string, now time.Time) time.Duration {
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil {
		return time.Duration(max(secs, 0)) * time.Second
	}
	if t, err := http.ParseTime(s); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// ConnectionError is a call that got no HTTP answer (refused, reset, DNS).
type ConnectionError struct{ Err error }

func (e *ConnectionError) Error() string { return "sportsapi: connection error: " + e.Err.Error() }
func (e *ConnectionError) Unwrap() error { return e.Err }

// TimeoutError is an attempt that ran past the client's timeout.
type TimeoutError struct{ Err error }

func (e *TimeoutError) Error() string { return "sportsapi: timeout: " + e.Err.Error() }
func (e *TimeoutError) Unwrap() error { return e.Err }
