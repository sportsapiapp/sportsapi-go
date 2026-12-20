package sportsapi

import (
	"context"
	"net/http"
	"testing"
)

// Compiled, never run: Tracking.Timeline was published as Timeline(ctx, id) and gained its first query parameter
// (types); both call forms must keep compiling.
var _ = func(ctx context.Context, c *Client) {
	_, _ = c.Tracking.Timeline(ctx, 1)
	_, _ = c.Tracking.Timeline(ctx, 1, nil)
	_, _ = c.Tracking.Timeline(ctx, 1, &TrackingTimelineParams{Types: Ptr("matchSituation")})
}

func TestTimelineKeepsItsCallForm(t *testing.T) {
	var queries []string
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		writeJSON(w, 200, `{"data":[],"meta":{}}`)
	})
	ctx := context.Background()
	if _, err := c.Tracking.Timeline(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Tracking.Timeline(ctx, 7, &TrackingTimelineParams{Types: Ptr("matchSituation,possession")}); err != nil {
		t.Fatal(err)
	}
	want := []string{"", "types=matchSituation%2Cpossession"}
	if len(queries) != len(want) || queries[0] != want[0] || queries[1] != want[1] {
		t.Errorf("queries = %q, want %q", queries, want)
	}
}
