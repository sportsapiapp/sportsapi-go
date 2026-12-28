package sportsapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func noWait(int) time.Duration { return 0 }

func testClient(t *testing.T, h http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(append([]Option{WithAPIKey("sk_test_x"), WithBaseURL(srv.URL), withBackoff(noWait)}, opts...)...)
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestHeadersPathAndQuery(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk_test_x" {
			t.Errorf("Authorization = %q", got)
		}
		if ua := r.Header.Get("User-Agent"); ua != "sportsapi-go/"+Version {
			t.Errorf("User-Agent = %q", ua)
		}
		if r.URL.Path != "/v2/leagues/17/standings" || r.URL.RawQuery != "season=61627&type=home" {
			t.Errorf("url = %s", r.URL)
		}
		writeJSON(w, 200, `{"data":[{"position":1}],"meta":{"season":61627,"type":"home","count":1}}`)
	})
	res, err := c.Leagues.Standings(context.Background(), 17, &LeaguesStandingsParams{Season: 61627, Type: Ptr("home")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Meta.Count == nil || *res.Meta.Count != 1 || res.Status != 200 {
		t.Errorf("meta = %+v", res.Meta)
	}
	var rows []map[string]any
	if err := json.Unmarshal(res.Data, &rows); err != nil || len(rows) != 1 {
		t.Errorf("data = %s", res.Data)
	}
}

func TestRequiredParams(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("no call expected") })
	if _, err := c.Leagues.Standings(context.Background(), 17, nil); err == nil {
		t.Error("nil params with a required season must fail")
	}
}

func TestPostBody(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || string(b) != `{"league":17,"season":61627,"format":"csv"}` {
			t.Errorf("%s %s %s", r.Method, r.Header.Get("Content-Type"), b)
		}
		writeJSON(w, 202, `{"data":{"id":1,"league":17,"season":61627,"format":"csv","status":"pending","files":[]}}`)
	})
	res, err := c.Exports.Create(context.Background(), &ExportsCreateParams{League: 17, Season: 61627, Format: Ptr("csv")})
	if err != nil || res.Data.Status != "pending" || res.Status != 202 {
		t.Fatalf("%v %+v", err, res)
	}
}

func TestErrors(t *testing.T) {
	cases := []struct {
		status int
		code   string
		target error
	}{
		{400, "bad_request", ErrBadRequest},
		{401, "unauthorized", ErrUnauthorized},
		{402, "free_trial_ended", ErrPaymentRequired},
		{403, "endpoint_not_in_plan", ErrForbidden},
		{404, "no_data", ErrNotFound},
		{429, "quota_exceeded", ErrRateLimited},
		{500, "internal_error", ErrServer},
		{502, "bad_gateway", ErrServer},
	}
	for _, tc := range cases {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			writeJSON(w, tc.status, `{"error":{"code":"`+tc.code+`","message":"m"}}`)
		})
		_, err := c.Fixtures.Get(context.Background(), 1)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != tc.code || apiErr.Message != "m" || !errors.Is(err, tc.target) {
			t.Errorf("%d: %v", tc.status, err)
		}
		if calls.Load() != 1 {
			t.Errorf("%d: %d calls, want 1 (not retried)", tc.status, calls.Load())
		}
	}
}

func TestRetries(t *testing.T) {
	t.Run("503 then ok", func(t *testing.T) {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) < 3 {
				writeJSON(w, 503, `{"error":{"code":"upstream_unavailable","message":"x"}}`)
				return
			}
			writeJSON(w, 200, `{"data":{"id":1}}`)
		})
		if _, err := c.Fixtures.Get(context.Background(), 1); err != nil || calls.Load() != 3 {
			t.Fatalf("%v after %d calls", err, calls.Load())
		}
	})
	t.Run("rate_limited waits Retry-After", func(t *testing.T) {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				writeJSON(w, 429, `{"error":{"code":"rate_limited","message":"x"}}`)
				return
			}
			writeJSON(w, 200, `{"data":{"id":1}}`)
		})
		start := time.Now()
		if _, err := c.Fixtures.Get(context.Background(), 1); err != nil {
			t.Fatal(err)
		}
		if el := time.Since(start); el < 900*time.Millisecond {
			t.Errorf("waited %s, want the Retry-After second", el)
		}
	})
	t.Run("Retry-After over 60 s fails at once", func(t *testing.T) {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "3600")
			writeJSON(w, 503, `{"error":{"code":"upstream_unavailable","message":"x"}}`)
		})
		_, err := c.Fixtures.Get(context.Background(), 1)
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.RetryAfter != time.Hour || calls.Load() != 1 {
			t.Errorf("%v, %d calls", err, calls.Load())
		}
	})
	t.Run("connection errors: GET retried, POST not", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
		}))
		defer srv.Close()
		c := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), withBackoff(noWait))
		_, err := c.Fixtures.Get(context.Background(), 1)
		var ce *ConnectionError
		if !errors.As(err, &ce) || calls.Load() != 3 {
			t.Errorf("GET: %v after %d calls", err, calls.Load())
		}
		calls.Store(0)
		_, err = c.Exports.Create(context.Background(), &ExportsCreateParams{League: 1, Season: 1})
		if !errors.As(err, &ce) || calls.Load() != 1 {
			t.Errorf("POST: %v after %d calls", err, calls.Load())
		}
	})
	t.Run("timeout", func(t *testing.T) {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			writeJSON(w, 200, `{"data":{}}`)
		}, WithTimeout(20*time.Millisecond), WithMaxRetries(0))
		_, err := c.Fixtures.Get(context.Background(), 1)
		var te *TimeoutError
		if !errors.As(err, &te) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestNoKey(t *testing.T) {
	t.Setenv("SPORTSAPI_API_KEY", "")
	if _, err := NewClient().Sports.List(context.Background()); !errors.Is(err, ErrNoAPIKey) {
		t.Errorf("err = %v", err)
	}
}

func TestEnvFallbacks(t *testing.T) {
	t.Setenv("SPORTSAPI_API_KEY", "sk_env")
	t.Setenv("SPORTSAPI_BASE_URL", "http://example.test/")
	c := NewClient()
	if c.apiKey != "sk_env" || c.BaseURL() != "http://example.test" {
		t.Errorf("%q %q", c.apiKey, c.BaseURL())
	}
	if NewClient(WithBaseURL("http://other")).BaseURL() != "http://other" {
		t.Error("option must beat the environment")
	}
}

func TestPages(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		next := page != "2"
		writeJSON(w, 200, `{"data":[],"meta":{"page":`+page+`,"hasNextPage":`+map[bool]string{true: "true", false: "false"}[next]+`}}`)
	})
	var seen []int64
	for res, err := range c.Teams.FixturesPages(context.Background(), 5, &TeamsFixturesParams{Type: Ptr("recent")}) {
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, *res.Meta.Page)
	}
	if len(seen) != 3 || seen[0] != 0 || seen[2] != 2 {
		t.Errorf("pages %v", seen)
	}
	n := 0
	for _, err := range c.Teams.FixturesPages(context.Background(), 5, &TeamsFixturesParams{Page: Ptr(int64(1))}) {
		if err != nil {
			t.Fatal(err)
		}
		n++
		break
	}
	if n != 1 {
		t.Error("break must stop the iterator")
	}
}

func TestPagesFollowCursor(t *testing.T) {
	var queries []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		switch r.URL.Query().Get("cursor") {
		case "":
			writeJSON(w, 200, `{"data":[],"meta":{"page":0,"hasNextPage":true,"nextCursor":"c1"}}`)
		case "c1":
			writeJSON(w, 200, `{"data":[],"meta":{"page":1,"hasNextPage":false,"nextCursor":null}}`)
		}
	})
	n := 0
	for _, err := range c.Fixtures.ListPages(context.Background(), &FixturesListParams{Date: "2026-11-22", Sport: Ptr("football")}) {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 2 || len(queries) != 2 || !strings.Contains(queries[1], "cursor=c1") || strings.Contains(queries[1], "page=") {
		t.Errorf("pages %d, queries %v", n, queries)
	}
}

// A walk resumed from a cursor the caller holds sends that cursor and no page; a second walk over the same iterator
// starts where the first did (2026-12-24).
func TestPagesFromAGivenCursorAndTwice(t *testing.T) {
	var queries []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		queries = append(queries, "page="+q.Get("page")+" cursor="+q.Get("cursor"))
		if q.Get("cursor") == "c2" {
			writeJSON(w, 200, `{"data":[],"meta":{"hasNextPage":false,"nextCursor":null}}`)
			return
		}
		writeJSON(w, 200, `{"data":[],"meta":{"hasNextPage":true,"nextCursor":"c2"}}`)
	})
	for _, err := range c.Fixtures.ListPages(context.Background(), &FixturesListParams{Date: "2026-11-22", Cursor: Ptr("c1")}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(queries, "|"); got != "page= cursor=c1|page= cursor=c2" {
		t.Errorf("resumed walk: %s", got)
	}
	queries = nil
	seq := c.Fixtures.ListPages(context.Background(), &FixturesListParams{Date: "2026-11-22"})
	for range 2 {
		n := 0
		for _, err := range seq {
			if err != nil {
				t.Fatal(err)
			}
			if n++; n == 1 {
				break
			}
		}
	}
	if got := strings.Join(queries, "|"); got != "page=0 cursor=|page=0 cursor=" {
		t.Errorf("two walks: %s", got)
	}
}

// Every generated type must decode what the API sends, raw ones included.
func TestFixtureMarketsDecodes(t *testing.T) {
	const data = `{"event":{"id":5},"markets":[]}`
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, `{"data":`+data+`,"meta":{}}`) })
	res, err := c.Premium.FixtureMarkets(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	var one PremiumEventMarkets
	if err := json.Unmarshal(res.Data, &one); err != nil || one.Event.ID != 5 {
		t.Errorf("data %s: %v", res.Data, err)
	}
}

func TestCall(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/fixtures/9/heatmap/4" {
			t.Errorf("path %s", r.URL.Path)
		}
		writeJSON(w, 200, `{"data":{}}`)
	})
	op, ok := OperationByID("fixtures.heatmap")
	if !ok {
		t.Fatal("no fixtures.heatmap")
	}
	if _, err := c.Call(context.Background(), op, map[string]string{"id": "9", "playerId": "4"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(context.Background(), op, map[string]string{"id": "x", "playerId": "4"}); err == nil {
		t.Error("a non-integer id must fail before the call")
	}
	st, _ := OperationByID("leagues.standings")
	if _, err := c.Call(context.Background(), st, map[string]string{"id": "1", "season": "2", "type": "nope"}); err == nil {
		t.Error("an enum value outside the list must fail")
	}
}

func TestOperationsTable(t *testing.T) {
	ids := map[string]bool{}
	for _, o := range Operations {
		if ids[o.ID] {
			t.Errorf("%s twice", o.ID)
		}
		ids[o.ID] = true
		if o.Tag == "stream" {
			t.Error("stream.ticket must not be generated")
		}
	}
	for _, id := range []string{"fixtures.lineups", "leagues.standings", "livescores.list", "search.query", "exports.create"} {
		if !ids[id] {
			t.Errorf("missing %s", id)
		}
	}
	tf, _ := OperationByID("teams.fixtures")
	if !tf.Paged {
		t.Error("teams.fixtures must be paged")
	}
	sm, _ := OperationByID("fixtures.shotmap")
	if len(sm.Plans) == 0 {
		t.Error("the shot map carries its plans")
	}
}

func TestMergePatchSidesChange(t *testing.T) {
	held := map[string]any{"home": map[string]any{"id": 1}, "homeScore": map[string]any{"innings": map[string]any{"inning1": map[string]any{"runs": 9}}}}
	MergePatch(held, map[string]any{"home": map[string]any{"id": 2}, "homeScore": map[string]any{"innings": map[string]any{"inning1": nil}}})
	if n := len(held["homeScore"].(map[string]any)["innings"].(map[string]any)); n != 0 || held["home"].(map[string]any)["id"] != 2 {
		t.Errorf("the old side survives: %v", held)
	}
}

func TestMergePatch(t *testing.T) {
	var held map[string]any
	_ = json.Unmarshal([]byte(`{"homeScore":{"current":1,"periods":{"period1":1,"period2":0}},"clock":{"periodStartedAt":"x","periodOffsetSeconds":0},"status":{"type":"inprogress"},"tags":[1,2]}`), &held)
	var patch map[string]any
	_ = json.Unmarshal([]byte(`{"homeScore":{"current":2,"periods":{"period2":1,"period1":null}},"clock":null,"tags":[3],"winner":"home"}`), &patch)
	MergePatch(held, patch)
	got, _ := json.Marshal(held)
	want := `{"clock":null,"homeScore":{"current":2,"periods":{"period2":1}},"status":{"type":"inprogress"},"tags":[3],"winner":"home"}`
	if string(got) != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}
