# SportsAPI for Go — SDK and `sportsapi` CLI

The Go SDK and command line of [SportsAPI](https://sportsapi.app): live scores, fixtures,
lineups, statistics, standings, teams, players and more for 20+ sports, over REST and a
WebSocket stream. API reference: <https://sportsapi.app/docs>.

## Install

```bash
go get github.com/sportsapiapp/sportsapi-go/v2        # the SDK
go install github.com/sportsapiapp/sportsapi-go/v2/cmd/sportsapi@latest   # the CLI
```

Requires Go 1.26 or newer.

Or a release binary from [GitHub Releases](https://github.com/sportsapiapp/sportsapi-go/releases)
(macOS, Linux, Windows × amd64, arm64; `checksums.txt` beside them). On macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/sportsapiapp/sportsapi-go/main/install.sh | sh
```

It installs into `/usr/local/bin` when writable, else `~/.local/bin` (`SPORTSAPI_INSTALL_DIR`
overrides; `SPORTSAPI_VERSION=1.0.0` pins a version). On Windows, download
`sportsapi_<version>_windows_amd64.zip` (or `_arm64`) from the releases page, unzip
`sportsapi.exe` into a folder on your `PATH`, or use `go install` as above.

From source: `go build -o sportsapi ./cmd/sportsapi`.

## SDK

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/sportsapiapp/sportsapi-go/v2"
)

func main() {
	ctx := context.Background()
	client := sportsapi.NewClient() // reads SPORTSAPI_API_KEY

	live, err := client.Livescores.List(ctx, &sportsapi.LivescoresListParams{Sport: sportsapi.Ptr("football")})
	if err != nil {
		log.Fatal(err)
	}
	for _, f := range live.Data {
		// Nullable fields are pointers: a side not decided yet is nil, a score before the start too.
		if f.Home != nil && f.Away != nil && f.HomeScore.Current != nil && f.AwayScore.Current != nil {
			fmt.Println(f.Home.Name, *f.HomeScore.Current, "-", *f.AwayScore.Current, f.Away.Name)
		}
	}

	// The Premier League (195828) and its 2026/27 season (200386)
	table, err := client.Leagues.Standings(ctx, 195828, &sportsapi.LeaguesStandingsParams{Season: 200386})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(table.Data), "teams")
}
```

The package's `Example` functions (on [pkg.go.dev](https://pkg.go.dev/github.com/sportsapiapp/sportsapi-go/v2))
show each of these in full.

- One field per API tag (`Fixtures`, `Teams`, `Players`, `Leagues`, `Livescores`, `Search`, …),
  one method per operation. Path parameters are positional; query parameters are a
  `*<Tag><Action>Params` struct — required ones plain fields, optional ones pointers
  (`sportsapi.Ptr`).
- Every method returns `*Response[D, M]`: the typed `Data` and `Meta`, plus `Status`, `Header`
  and the `Raw` body.
- Errors: `*sportsapi.APIError` (`Status`, `Code`, `Message`, `UpgradeURL`, `RetryAfter`,
  `Header` — with `RateLimit-Limit` / `-Remaining` / `-Reset` —, `Body`), matched with
  `errors.Is(err, sportsapi.ErrNotFound)` (also `ErrBadRequest`, `ErrUnauthorized`,
  `ErrPaymentRequired` — 402 `free_trial_ended` —, `ErrForbidden`, `ErrRateLimited`,
  `ErrUnavailable`, `ErrServer`); `*ConnectionError` and `*TimeoutError` when no answer came; a
  canceled or expired `ctx` returns the context's own error. A successful answer's headers are on
  `Response.Header`.
- Retries: a 429 `rate_limited` or a 503 is retried (2 times by default, `WithMaxRetries`),
  waiting `Retry-After` (at most 60 s); a network error or a timeout only on a GET.
- Paging: operations with pages have a `…Pages` iterator:

  ```go
  for page, err := range client.Teams.FixturesPages(ctx, 3758, &sportsapi.TeamsFixturesParams{Type: sportsapi.Ptr("recent")}) {
  	if err != nil { log.Fatal(err) }
  	fmt.Println(len(page.Data)) // break out of the loop to stop sooner
  }
  ```

  It stops when `Meta.HasNextPage` is false. If the last page has `Meta.Truncated`, the list may go on past the
  last page the API serves, and `Meta.Hint` says how to reach the rest.

- `client.Call(ctx, op, map[string]string{…})` sends any operation of `sportsapi.Operations` by
  its id and returns the raw body.
- `WithHTTPClient` takes your own `*http.Client` (a proxy, a custom dialer or TLS config); the
  WebSocket handshake uses it too. `WithTimeout` (30 s per attempt by default) and
  `WithBaseURL` / `SPORTSAPI_BASE_URL` complete the options.

### WebSocket stream (Business and Enterprise plans)

```go
s, err := client.Stream(ctx, []string{"livescores", "fixture:201331"}, nil)
if err != nil {
	log.Fatal(err)
}
defer s.Close()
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
log.Println(s.Err()) // nil after Close or a canceled ctx
```

The stream mints a ticket, subscribes, replays what it missed after a reconnect (`lastSeq`),
resyncs a channel on a sequence gap (the state is right again; the lost frames themselves do
not come) and merges deltas into each channel's state
(`Fixtures`, `Fixture`, `Race`, `Odds` — markets merged by key, `Tracking` — `ball` frames appended,
`trackedEvent` added by key, `timelineEvent` upserted or removed by key, `trackingStatus` applied; `State`). It reconnects by itself with backoff and ends only on
`Close`, the context, a ticket refused for the account (401, 402 `free_trial_ended`, 403,
429 `quota_exceeded`) or a policy close (key revoked, plan changed); `s.Err()` then says why.

A resync brings the channel's state up to date, not the skipped frames themselves. When a `snapshot`
comes that no subscribe asked for, read the match's events and statistics over REST again.
**Drain `Frames`**: when its buffer (`StreamOptions.Buffer`, 256 by default) is full, the stream
stops reading the socket until you take a frame, and the server may drop a client that falls
behind. Read it in a loop of its own and hand slow work to another goroutine.
A connection that brings nothing — not even the server's `ping` — for 2.5 heartbeats died
without a close (a sleep, another network): it is dropped and opened again at once. Set
`StreamOptions.OnReconnected` to read REST again after a reconnect — frames sent while it was
down are replayed only on plans with replay.
The stream asks for permessage-deflate without context takeover, so the first snapshot of a channel
arrives about ten times smaller; a server or proxy that declines it gets plain frames. Set
`StreamOptions.NoCompression` (CLI: `sportsapi watch --no-compression`) to ask for plain frames.

After a skipped frame and a lost connection, frames you already received can arrive again, in order. If you count or sum frames, remember the `Channel` + `Seq` pairs you handled. Do not drop every frame with a `seq` below your highest: the missed frame is one of them.

## CLI

```bash
sportsapi login                                        # key into the OS keychain (checked first)
sportsapi livescores list --sport football -o table
sportsapi fixtures lineups 201331
sportsapi leagues standings 195828 --season 200386 -o csv
sportsapi search query arsenal --fields id,type,name -o table
sportsapi teams fixtures 3758 --type recent --all -o jsonl
sportsapi watch livescores sport:tennis               # frames as JSON lines
sportsapi watch fixture:201331 --state                # the merged fixture after each change
sportsapi tracking events 201331 --type pass --all -o jsonl  # tracked events (Enterprise)
sportsapi watch tracking:201331                       # live ball frames, tracked events and timeline events
```

`sportsapi <tag> <action>` exists for every operation (`sportsapi --help`, `sportsapi fixtures
--help`). Output: `-o json` (the envelope, default), `jsonl`, `table`, `csv` (the rows of
`data`), `--fields a,b.c`, `--raw`. The key: `--api-key` > `SPORTSAPI_API_KEY` > keychain >
`~/.config/sportsapi/config.json`. Exit codes are listed in `sportsapi --help`.

## License

MIT — see [LICENSE](LICENSE). Changes: [CHANGELOG.md](CHANGELOG.md).
