package sportsapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPIErrorFields(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Limit", "500")
		w.Header().Set("RateLimit-Remaining", "0")
		w.Header().Set("RateLimit-Reset", "3600")
		w.Header().Set("Retry-After", "3600")
		writeJSON(w, 429, `{"error":{"code":"quota_exceeded","message":"used up","upgradeUrl":"https://sportsapi.app/pricing"}}`)
	})
	_, err := c.Sports.List(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if apiErr.UpgradeURL != "https://sportsapi.app/pricing" || apiErr.RetryAfter != time.Hour ||
		apiErr.Header.Get("RateLimit-Remaining") != "0" || !errors.Is(err, ErrRateLimited) || errors.Is(err, ErrServer) {
		t.Errorf("%+v", apiErr)
	}
	if got := apiErr.Error(); got != "sportsapi: HTTP 429 quota_exceeded: used up" {
		t.Errorf("Error() = %q", got)
	}
}

func TestAPIErrorWithoutJSONBody(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>bad gateway</html>"))
	}, WithMaxRetries(0))
	_, err := c.Sports.List(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "" || apiErr.Message != "Bad Gateway" || !errors.Is(err, ErrServer) {
		t.Errorf("err = %v", err)
	}
}

func TestFreeTrialEndedIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 402, `{"error":{"code":"free_trial_ended","message":"ended","upgradeUrl":"https://sportsapi.app/pricing"}}`)
	})
	_, err := c.Sports.List(context.Background())
	if !errors.Is(err, ErrPaymentRequired) || calls.Load() != 1 {
		t.Errorf("%v after %d calls", err, calls.Load())
	}
}

func TestEndedProductIsReadable(t *testing.T) {
	const message = "Premium odds ended on 27 December 2026."
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 410, `{"error":{"code":"premium_odds_ended","message":"`+message+`"}}`)
	})
	_, err := c.Sports.List(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 410 || apiErr.Code != "premium_odds_ended" || !strings.Contains(err.Error(), message) || calls.Load() != 1 {
		t.Errorf("%v after %d calls", err, calls.Load())
	}
}

func TestRateLimitedWithoutRetryAfterBacksOff(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeJSON(w, 429, `{"error":{"code":"rate_limited","message":"slow down"}}`)
			return
		}
		writeJSON(w, 200, `{"data":[]}`)
	})
	if _, err := c.Sports.List(context.Background()); err != nil || calls.Load() != 2 {
		t.Errorf("%v after %d calls", err, calls.Load())
	}
}

func TestRetriesStopAtMaxRetries(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 503, `{"error":{"code":"upstream_unavailable","message":"x"}}`)
	}, WithMaxRetries(1))
	if _, err := c.Sports.List(context.Background()); !errors.Is(err, ErrUnavailable) || calls.Load() != 2 {
		t.Errorf("%v after %d calls", err, calls.Load())
	}
}

func TestCanceledContext(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		writeJSON(w, 200, `{"data":[]}`)
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, err := c.Sports.List(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	var te *TimeoutError
	if errors.As(err, &te) {
		t.Error("a caller's cancellation is not a TimeoutError")
	}
}

func TestContextDeadlineIsTheCallersError(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		writeJSON(w, 200, `{"data":[]}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Sports.List(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestCancelDuringRetryWait(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "30")
		writeJSON(w, 503, `{"error":{"code":"upstream_unavailable","message":"x"}}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Sports.List(ctx)
	if !errors.Is(err, ErrUnavailable) || calls.Load() != 1 || time.Since(start) > 5*time.Second {
		t.Errorf("%v after %d calls in %s", err, calls.Load(), time.Since(start))
	}
}

func TestDecodeError(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"data":"not a list"}`)
	})
	_, err := c.Sports.List(context.Background())
	var de *DecodeError
	if !errors.As(err, &de) || string(de.Body) != `{"data":"not a list"}` {
		t.Errorf("err = %v", err)
	}
}

func TestPagesStopOnError(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			writeJSON(w, 404, `{"error":{"code":"not_found","message":"gone"}}`)
			return
		}
		writeJSON(w, 200, `{"data":[],"meta":{"page":0,"hasNextPage":true}}`)
	})
	var errs []error
	pagesSeen := 0
	for res, err := range c.Teams.FixturesPages(context.Background(), 5, &TeamsFixturesParams{Type: Ptr("recent")}) {
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if res != nil {
			pagesSeen++
		}
	}
	if pagesSeen != 1 || len(errs) != 1 || !errors.Is(errs[0], ErrNotFound) || calls.Load() != 2 {
		t.Errorf("pages %d, errs %v, calls %d", pagesSeen, errs, calls.Load())
	}
}
