package sportsapi_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	sportsapi "github.com/sportsapiapp/sportsapi-go/v2"
)

// The ids below are SportsAPI's own: the Premier League (195828), its 2026/27 season (200386),
// Arsenal (3758) and an Arsenal fixture (201331). Search finds any other.

// score formats one side's score; it is null before the start.
func score(s sportsapi.ScoreSide) string {
	if s.Current == nil {
		return "-"
	}
	return strconv.FormatFloat(*s.Current, 'f', -1, 64)
}

// name is a team's name; a fixture's side is null while it is not decided yet (a cup draw).
func name(t *sportsapi.TeamRef) string {
	if t == nil {
		return "TBD"
	}
	return t.Name
}

func Example() {
	ctx := context.Background()
	client := sportsapi.NewClient(sportsapi.WithAPIKey("sk_live_…")) // or set SPORTSAPI_API_KEY

	live, err := client.Livescores.List(ctx, &sportsapi.LivescoresListParams{Sport: sportsapi.Ptr("football")})
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range live.Data {
		fmt.Println(name(f.Home), score(f.HomeScore), "-", score(f.AwayScore), name(f.Away))
	}
}

func ExampleLeaguesService_Standings() {
	ctx := context.Background()
	client := sportsapi.NewClient()
	table, err := client.Leagues.Standings(ctx, 195828, &sportsapi.LeaguesStandingsParams{Season: 200386})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(table.Data))
}

func ExampleFixturesService_Lineups() {
	ctx := context.Background()
	client := sportsapi.NewClient()
	lineups, err := client.Fixtures.Lineups(ctx, 201331)
	if err != nil {
		log.Fatal(err)
	}
	if f := lineups.Data.Home.Formation; f != nil {
		fmt.Println("home formation", *f)
	}
	fmt.Println(len(lineups.Data.Home.Players), "home players")
}

func ExampleTeamsService_FixturesPages() {
	ctx := context.Background()
	client := sportsapi.NewClient()
	pages := 0
	for page, err := range client.Teams.FixturesPages(ctx, 3758, &sportsapi.TeamsFixturesParams{Type: sportsapi.Ptr("recent")}) {
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(len(page.Data), "fixtures")
		if pages++; pages == 3 {
			break // stop whenever you like
		}
	}
}

func ExampleAPIError() {
	ctx := context.Background()
	client := sportsapi.NewClient()
	_, err := client.Fixtures.Get(ctx, 201331)
	var apiErr *sportsapi.APIError
	switch {
	case err == nil:
	case errors.Is(err, sportsapi.ErrNotFound):
		fmt.Println("no such fixture")
	case errors.Is(err, sportsapi.ErrPaymentRequired), errors.Is(err, sportsapi.ErrForbidden):
		if errors.As(err, &apiErr) {
			fmt.Println(apiErr.Code, "— plans:", apiErr.UpgradeURL)
		}
	case errors.Is(err, sportsapi.ErrRateLimited):
		if errors.As(err, &apiErr) {
			fmt.Println("retry in", apiErr.RetryAfter, "remaining", apiErr.Header.Get("RateLimit-Remaining"))
		}
	default:
		log.Fatal(err)
	}
}

func ExampleClient_Stream() {
	ctx := context.Background()
	client := sportsapi.NewClient()
	s, err := client.Stream(ctx, []string{"livescores", "fixture:201331"}, &sportsapi.StreamOptions{
		OnReconnected: func(down time.Duration) { log.Println("reconnected after", down, "- read REST again") },
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	// Read Frames in its own loop and keep it quick: a full buffer stops the stream reading.
	for f := range s.Frames() {
		switch v := f.Value.(type) {
		case *sportsapi.WsDelta:
			fmt.Println("delta", v.ID)
		case *sportsapi.WsError:
			fmt.Println("error", v.Code)
		}
		live, _ := s.Fixtures("livescores") // the merged state, any time
		_ = live
	}
	if err := s.Err(); err != nil { // nil after Close or a canceled ctx
		log.Fatal(err)
	}
}
