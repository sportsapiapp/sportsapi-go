package sportsapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestFatalTicketErrors(t *testing.T) {
	cases := []struct {
		err   error
		fatal bool
	}{
		{&APIError{Status: 401, Code: "unauthorized"}, true},
		{&APIError{Status: 402, Code: "free_trial_ended"}, true},
		{&APIError{Status: 403, Code: "ws_not_available"}, true},
		{&APIError{Status: 429, Code: "quota_exceeded"}, true},
		{&APIError{Status: 429, Code: "rate_limited"}, false},
		{&APIError{Status: 503, Code: "upstream_unavailable"}, false},
		{&APIError{Status: 500, Code: "internal_error"}, false},
		{&ConnectionError{Err: errors.New("reset")}, false},
		{&StreamClosedError{Code: 1008, Reason: "api key revoked"}, true},
		{ErrProtocol, true},
	}
	for _, tc := range cases {
		if got := fatal(tc.err); got != tc.fatal {
			t.Errorf("fatal(%v) = %v, want %v", tc.err, got, tc.fatal)
		}
	}
}

// A reconnect whose ticket answers 402 free_trial_ended ends the stream with that error, once.
func TestStreamEndsWhenTheTrialEnds(t *testing.T) {
	var tickets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/stream/ticket" {
			if tickets.Add(1) > 1 {
				writeJSON(w, 402, `{"error":{"code":"free_trial_ended","message":"ended","upgradeUrl":"https://sportsapi.app/pricing"}}`)
				return
			}
			writeJSON(w, 200, `{"data":{"ticket":"t","url":"ws://`+r.Host+`/?ticket=t","expiresInSeconds":30}}`)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"welcome","protocol":5,"heartbeatMs":30000}`))
		_, _, _ = conn.Read(context.Background()) // the subscribe
		_ = conn.Close(websocket.StatusGoingAway, "")
	}))
	t.Cleanup(srv.Close)
	c := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), withBackoff(noWait))
	s, err := c.Stream(context.Background(), []string{"livescores"}, &StreamOptions{backoff: noWait})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		for range s.Frames() {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream kept reconnecting")
	}
	var apiErr *APIError
	if !errors.Is(s.Err(), ErrPaymentRequired) || !errors.As(s.Err(), &apiErr) || apiErr.UpgradeURL == "" {
		t.Errorf("Err = %v", s.Err())
	}
	if n := tickets.Load(); n != 2 {
		t.Errorf("%d tickets, want 2", n)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Duration{
		"":                              0,
		"7":                             7 * time.Second,
		"-3":                            0,
		"soon":                          0,
		"Fri, 04 Dec 2026 12:00:30 GMT": 30 * time.Second,
		"Fri, 04 Dec 2026 11:00:00 GMT": 0,
	}
	for in, want := range cases {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", in, got, want)
		}
	}
}
