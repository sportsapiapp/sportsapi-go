# Changelog

## 1.3.0 — 2026-12-09

Regenerated from the API contract of 2026-12-09.

- New fields: `Incident.key`, `TeamDetail.relatedTeams`, `AgencyDetail.image`.
- Documentation of 1 type or operation updated.
- `StreamOptions.NoCompression` turns off the stream's permessage-deflate (it stays on by default); the CLI's
  `watch` has `--no-compression` for the same.

## 1.2.0 — 2026-12-08

Regenerated from the API contract of 2026-12-07.

- New fields: `LiveWireEvent.correction`.
- New types: `InjuryStatus: values questionable`.
- Documentation of 7 types and operations updated.
- The stream asks for permessage-deflate without context takeover, which the server supports: the first snapshot
  of a channel arrives about ten times smaller. A server or proxy that declines it gets uncompressed frames as before.

## 1.1.0 — 2026-12-07

Regenerated from the API contract of 2026-12-07.

- New fields: `OddsChoice.settlement`, `TrackedEvent.violation`.
- New types: `OddsSettlement`, `TennisViolation`.
- Documentation of 48 types and operations updated.

## 1.0.1 — 2026-12-04

- The `sportsapi` CLI installed with `go install …@vX.Y.Z` reports its version (it said `dev`; the release
  binaries were already right).

## 1.0.0 — 2026-12-04

First public release.

- Go SDK (`github.com/sportsapiapp/sportsapi-go`): one typed method per REST operation,
  generated from the API's OpenAPI document, each returning the whole `{ data, meta }` envelope.
- Errors: `*APIError` with `errors.Is` sentinels per status (`ErrPaymentRequired` for 402
  `free_trial_ended`, with `UpgradeURL`), the answer's headers and `Retry-After` (seconds or an
  HTTP date); `*ConnectionError`, `*TimeoutError`.
- Retries of 429 `rate_limited` and 503 (Retry-After, at most 60 s a wait), of connection errors
  and timeouts on GET only; 30 s per attempt by default.
- `…Pages` iterators (`iter.Seq2`) on every paged operation, following `nextCursor` where served.
- WebSocket stream (protocol 5): ticket, subscribe with replay (`lastSeq`), sequence-gap resync,
  merged per-channel state (fixtures, races, odds, tracking), reconnect with backoff, silent
  connection detection, `OnReconnected`; a ticket refused for the account (401, 402, 403, 429
  `quota_exceeded`) ends the stream with that error.
- The `sportsapi` CLI: every operation as `sportsapi <tag> <action>`, `-o json|jsonl|table|csv`,
  `--fields`, `--all`, `login` / `logout` (OS keychain), `watch` for the stream, documented exit
  codes.
