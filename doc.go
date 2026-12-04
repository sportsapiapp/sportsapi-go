// Package sportsapi is the Go SDK of the SportsAPI REST and WebSocket API (https://sportsapi.app).
//
//	client := sportsapi.NewClient(sportsapi.WithAPIKey("sk_live_…"))
//	res, err := client.Fixtures.Lineups(ctx, 201331)
//	if err != nil { … }
//	fmt.Println(len(res.Data.Home.Players), "home players")
//
// Every tag of the API (fixtures, teams, players, leagues, …) is a field of Client with one
// method per operation, named after the operation's permanent id (fixtures.lineups →
// Fixtures.Lineups). Path parameters are positional after the context; query parameters (and a
// POST's body) are a *<Tag><Action>Params struct. A method returns the whole envelope:
// Response[D, M] with the typed Data and Meta.
//
// Errors with an HTTP status are *APIError; errors.Is matches them against ErrBadRequest,
// ErrUnauthorized, ErrPaymentRequired, ErrForbidden, ErrNotFound, ErrRateLimited, ErrUnavailable and ErrServer. A 429
// rate_limited and a 503 are retried (Retry-After, at most 60 s a wait); a connection error or a
// timeout only on a GET. Paged operations also have a …Pages method returning an iterator.
//
// Client.Stream opens the WebSocket stream (ticket, subscribe, replay, delta merge, reconnect)
// and keeps each channel's state. Drain Stream.Frames: a full buffer stops the stream reading.
//
// The types, the methods and the Operations table are generated from the OpenAPI document by
// internal/gen (go generate).
package sportsapi

//go:generate go run ./internal/gen/cmd -spec openapi.json -out .
