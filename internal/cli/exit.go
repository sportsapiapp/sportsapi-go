package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	sportsapi "github.com/sportsapiapp/sportsapi-go/v2"
)

// Exit codes, by error class (documented in the root command's help, exitCodesHelp).
const (
	exitOK          = 0
	exitGeneric     = 1 // anything else
	exitUsage       = 2 // bad flags or arguments, or the API's 400
	exitAuth        = 3 // no key, or the API's 401
	exitPayment     = 4 // 402: the Free trial ended (free_trial_ended)
	exitNotFound    = 5 // 404
	exitForbidden   = 6 // 403: not in the plan, history, IP allowlist, no WebSocket
	exitUnavailable = 7 // 429 or 503 after the retries
	exitNetwork     = 8 // no answer: connection failed or timed out
	exitServer      = 9 // another 5xx
)

const exitCodesHelp = `Exit codes:
  0  ok
  1  other error
  2  bad flags or arguments, or HTTP 400
  3  no API key, or HTTP 401
  4  HTTP 402 (free_trial_ended: buy a plan)
  5  HTTP 404 (not_found, no_data, not_supported)
  6  HTTP 403 (endpoint_not_in_plan, history_not_in_plan, ip_not_allowed, ws_not_available)
  7  HTTP 429 or 503 after the retries
  8  network error or timeout
  9  another HTTP 5xx`

// exitError carries an exit code.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func usageErrorf(format string, args ...any) error {
	return &exitError{code: exitUsage, err: fmt.Errorf(format, args...)}
}

func exitCode(err error) int {
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	var apiErr *sportsapi.APIError
	if errors.As(err, &apiErr) {
		return statusExit(apiErr.Status)
	}
	var ce *sportsapi.ConnectionError
	var te *sportsapi.TimeoutError
	if errors.As(err, &ce) || errors.As(err, &te) || errors.Is(err, context.DeadlineExceeded) {
		return exitNetwork
	}
	if errors.Is(err, sportsapi.ErrNoAPIKey) {
		return exitAuth
	}
	var sc *sportsapi.StreamClosedError
	if errors.As(err, &sc) {
		return exitForbidden
	}
	return exitGeneric
}

func statusExit(status int) int {
	switch {
	case status == http.StatusBadRequest:
		return exitUsage
	case status == http.StatusUnauthorized:
		return exitAuth
	case status == http.StatusPaymentRequired:
		return exitPayment
	case status == http.StatusForbidden:
		return exitForbidden
	case status == http.StatusNotFound:
		return exitNotFound
	case status == http.StatusServiceUnavailable || status == http.StatusTooManyRequests:
		return exitUnavailable
	case status >= 500:
		return exitServer
	}
	return exitGeneric
}

func errorText(err error) string {
	var apiErr *sportsapi.APIError
	if errors.As(err, &apiErr) {
		s := fmt.Sprintf("HTTP %d", apiErr.Status)
		if apiErr.Code != "" {
			s += " " + apiErr.Code
		}
		if apiErr.Message != "" {
			s += ": " + apiErr.Message
		}
		if apiErr.UpgradeURL != "" {
			s += " (plans: " + apiErr.UpgradeURL + ")"
		}
		return s
	}
	return strings.TrimPrefix(err.Error(), "sportsapi: ")
}
