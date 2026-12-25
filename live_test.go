package sportsapi

import (
	"context"
	"testing"
	"time"
)

// TestLive calls production (or SPORTSAPI_BASE_URL) with SPORTSAPI_API_KEY; skipped without a
// key. TESTS_MAY_REACH_HOSTS=api.sportsapi.app lets it out (internal/testnet). A few calls of the key's quota. With SPORTSAPI_LIVE_STREAM=1 it also opens the stream
// (Business or Enterprise plan) for a snapshot.
func TestLive(t *testing.T) {
	if apiKeyFromEnv() == "" {
		t.Skip("set SPORTSAPI_API_KEY to run against the live API")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	c := NewClient()
	sports, err := c.Sports.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sports.Data) == 0 {
		t.Fatal("no sports")
	}
	live, err := c.Livescores.List(ctx, &LivescoresListParams{Sport: Ptr("football")})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d sports, %d football fixtures live", len(sports.Data), len(live.Data))
	if len(live.Data) > 0 {
		if _, err := c.Fixtures.Get(ctx, live.Data[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	for res, err := range c.Teams.FixturesPages(ctx, 1, &TeamsFixturesParams{Type: Ptr("recent")}) {
		if err != nil {
			t.Logf("teams.fixtures pages: %v", err)
			break
		}
		if n++; n == 2 || res.Meta.HasNextPage == nil {
			break
		}
	}
	if !liveStreamFromEnv() {
		return
	}
	s, err := c.Stream(ctx, []string{"livescores"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for f := range s.Frames() {
		if f.Type == "snapshot" {
			fx, err := s.Fixtures("livescores")
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("stream snapshot: %d fixtures", len(fx))
			return
		}
	}
	t.Fatalf("stream ended: %v", s.Err())
}
