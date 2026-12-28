package sportsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ProtocolVersion is the WebSocket protocol this client implements.
const ProtocolVersion = 5

const (
	closePolicy        = websocket.StatusCode(1008)
	closeTryAgainLater = websocket.StatusCode(1013)
	// closeServiceRestart: the server is restarting (a deploy) — reconnect at once, spread over restartSpread.
	closeServiceRestart = websocket.StatusCode(1012)
	restartSpread       = 250 * time.Millisecond
	maxFrameBytes       = 64 << 20
	// defaultHeartbeat is the server's heartbeat until a welcome names it (heartbeatMs); the server sends a ping
	// frame every heartbeat.
	defaultHeartbeat = 30 * time.Second
	// silentHeartbeats: a connection that brought nothing — not even the server's ping — for this many heartbeats
	// is dead. A network change or a sleep can leave a socket the server dropped long ago with no close ever
	// arriving (2026-11-14).
	silentHeartbeats = 2.5
	// resyncRetry: an unanswered resync is sent again with the channel's next frame after this long.
	resyncRetry = 10 * time.Second
)

// silence is how long a connection with this heartbeat may bring nothing before it is dropped.
func silence(heartbeat time.Duration) time.Duration {
	return time.Duration(float64(heartbeat) * silentHeartbeats)
}

// liveTypes are the status types a fixture keeps its place in a list channel with.
var liveTypes = map[string]bool{"inprogress": true, "interrupted": true, "willcontinue": true}

// ErrProtocol is a welcome frame announcing a protocol other than ProtocolVersion.
var ErrProtocol = errors.New("sportsapi: the server speaks another WebSocket protocol")

// StreamClosedError ends a stream the server closed for good: 1008 for a reason other than an
// expired ticket (key revoked, account inactive, plan changed).
type StreamClosedError struct {
	Code   int
	Reason string
}

func (e *StreamClosedError) Error() string {
	return fmt.Sprintf("sportsapi: stream closed by the server (%d %s)", e.Code, e.Reason)
}

// Frame is one server frame as received. Value is its generated type (*WsSnapshot, *WsDelta,
// …), nil for a type this SDK does not know.
type Frame struct {
	Type    string
	Channel string
	Seq     *int64
	Raw     json.RawMessage
	Value   any
}

// StreamOptions configures Client.Stream.
type StreamOptions struct {
	// Buffer is the size of the Frames channel (default 256). When it is full the stream stops
	// reading the socket until the reader takes a frame: the server then sees a slow client and may
	// drop it (a reconnect follows). Read Frames in a loop of its own and hand slow work to another
	// goroutine, or raise Buffer for bursts.
	Buffer int
	// OnReconnected is called after a reconnect (the channels are subscribed again) with how long the stream
	// was down. Frames sent meanwhile are replayed only on plans with replay: read REST again for what you
	// show. It runs on the stream's goroutine — return quickly.
	OnReconnected func(down time.Duration)
	// NoCompression turns off permessage-deflate: the stream then asks for plain frames (for a proxy
	// that breaks compressed WebSocket frames, or to save CPU on a fast link).
	NoCompression bool
	// backoff replaces the reconnect delay (tests).
	backoff func(attempt int) time.Duration
}

// compressionMode is the dial's permessage-deflate mode: without context takeover, as the server
// offers it, unless the caller turned compression off.
func compressionMode(off bool) websocket.CompressionMode {
	if off {
		return websocket.CompressionDisabled
	}
	return websocket.CompressionNoContextTakeover
}

// gap marks a channel whose state misses something until its next full state.
type gap struct {
	resume  int64 // the last seq before it
	held    bool  // whether there was one
	askedAt time.Time
}

// Stream is an open WebSocket stream (Client.Stream). It reconnects by itself, replays what
// it missed (lastSeq) and keeps each channel's state. A connection that brings nothing — not even
// the server's ping — for 2.5 heartbeats is dead without a close (a network change, a sleep): it is
// dropped and opened again at once, and StreamOptions.OnReconnected is called.
type Stream struct {
	c       *Client
	ctx     context.Context
	cancel  context.CancelFunc
	frames  chan Frame
	backoff func(int) time.Duration
	onBack  func(time.Duration)
	// compress is the dial's permessage-deflate mode (StreamOptions.NoCompression).
	compress websocket.CompressionMode
	// heartbeat is the current connection's (its welcome's heartbeatMs); only the run goroutine uses it.
	heartbeat time.Duration

	mu       sync.Mutex
	conn     *websocket.Conn
	channels []string
	lastSeq  map[string]int64
	gaps     map[string]*gap
	lists    map[string]map[int64]map[string]any // livescores, sport:, league:, team:
	singles  map[string]map[string]any           // fixture:, race:, odds:, tracking:
	err      error
	closed   bool
}

// Stream opens the WebSocket stream and subscribes to channels (livescores, sport:{slug},
// fixture:{id}, league:{id}, team:{id}, race:{id}, odds:{id}, tracking:{id}). It returns once the
// first connection is welcomed; later drops reconnect in the background. Read the frames from
// Frames until it closes, then Err says why: nil after Close or a canceled ctx, else the error that
// ended it for good (*APIError of a refused ticket — 401, 402, 403, 429 quota_exceeded —,
// *StreamClosedError, ErrProtocol). Frames must be drained: see StreamOptions.Buffer.
func (c *Client) Stream(ctx context.Context, channels []string, opts *StreamOptions) (*Stream, error) {
	if opts == nil {
		opts = &StreamOptions{}
	}
	buf := opts.Buffer
	if buf <= 0 {
		buf = 256
	}
	sctx, cancel := context.WithCancel(ctx)
	s := &Stream{
		c: c, ctx: sctx, cancel: cancel,
		frames:   make(chan Frame, buf),
		backoff:  opts.backoff,
		onBack:   opts.OnReconnected,
		compress: compressionMode(opts.NoCompression),
		channels: slices.Clone(channels),
		lastSeq:  map[string]int64{},
		gaps:     map[string]*gap{},
		lists:    map[string]map[int64]map[string]any{},
		singles:  map[string]map[string]any{},
	}
	if s.backoff == nil {
		s.backoff = streamBackoff
	}
	conn, err := s.open()
	if err != nil {
		cancel()
		return nil, err
	}
	go s.run(conn)
	return s, nil
}

// streamBackoff is 1 s doubling to 30 s with ±30 % jitter.
func streamBackoff(attempt int) time.Duration {
	d := min(time.Second<<min(attempt, 5), 30*time.Second)
	return time.Duration(float64(d) * (0.7 + rand.Float64()*0.6))
}

// reconnectWait is the wait before the next connection: next to none after a 1012 that followed a welcome
// (attempt 0; a connection closed again before its welcome backs off), none after a welcomed connection went
// silent, at least 30 s after a 1013, the backoff otherwise.
func reconnectWait(err error, attempt int, backoff func(int) time.Duration) time.Duration {
	var de *dropError
	dropped := errors.As(err, &de)
	if dropped && de.silent && attempt == 0 {
		return 0
	}
	if dropped && de.code == closeServiceRestart && attempt == 0 {
		return time.Duration(rand.Float64() * float64(restartSpread))
	}
	wait := backoff(attempt)
	if dropped && de.code == closeTryAgainLater {
		wait = max(wait, 30*time.Second)
	}
	return wait
}

// Frames delivers every frame as received. It closes when the stream ends.
func (s *Stream) Frames() <-chan Frame { return s.frames }

// Err is why the stream ended: nil after Close or a canceled context, else the fatal error.
func (s *Stream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close ends the stream for good.
func (s *Stream) Close() error {
	s.mu.Lock()
	s.closed = true
	conn := s.conn
	s.mu.Unlock()
	s.cancel()
	if conn != nil {
		return conn.Close(websocket.StatusNormalClosure, "")
	}
	return nil
}

// Subscribe adds a channel (sent now when connected, else on the next connection).
func (s *Stream) Subscribe(channel string) error {
	s.mu.Lock()
	if !slices.Contains(s.channels, channel) {
		s.channels = append(s.channels, channel)
	}
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return nil
	}
	return s.send(conn, map[string]any{"type": "subscribe", "channel": channel})
}

// Unsubscribe drops a channel and its state.
func (s *Stream) Unsubscribe(channel string) error {
	s.mu.Lock()
	s.channels = slices.DeleteFunc(s.channels, func(c string) bool { return c == channel })
	delete(s.lastSeq, channel)
	delete(s.gaps, channel)
	delete(s.lists, channel)
	delete(s.singles, channel)
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return nil
	}
	return s.send(conn, map[string]any{"type": "unsubscribe", "channel": channel})
}

// Channels returns the channels the stream keeps subscribed.
func (s *Stream) Channels() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.channels)
}

// Fixtures returns the fixtures a list channel (livescores, sport:{slug}, league:{id}, team:{id}) holds
// now, by id.
func (s *Stream) Fixtures(channel string) ([]Fixture, error) {
	if isScoutChannel(channel) {
		return nil, nil
	}
	raw, err := s.listJSON(channel)
	if err != nil {
		return nil, err
	}
	var out []Fixture
	return out, json.Unmarshal(raw, &out)
}

// listJSON is a list-held channel's entries as a JSON array, by id.
func (s *Stream) listJSON(channel string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.lists[channel]
	ids := make([]int64, 0, len(held))
	for id := range held {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return json.Marshal(func() []map[string]any {
		out := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			out = append(out, held[id])
		}
		return out
	}())
}

// ScoutScores returns the scout scores a scoutScores or scoutScore:{id} channel holds now, by fixture id
// (Business and Enterprise; since 2026-12-16): the fastest available score from the live scout feed; may rarely be
// corrected (about 0.3 % of points); the canonical score fields remain authoritative.
func (s *Stream) ScoutScores(channel string) ([]ScoutScoreEntry, error) {
	var out []ScoutScoreEntry
	raw, err := s.listJSON(channel)
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(raw, &out)
}

// Fixture returns the fixture a fixture:{id} channel holds now (nil before its snapshot, or
// when the server had none).
func (s *Stream) Fixture(channel string) (*Fixture, error) {
	var f *Fixture
	return f, s.single(channel, &f)
}

// Race returns the RaceSnapshot a race:{id} channel holds now (nil before its snapshot).
func (s *Stream) Race(channel string) (*RaceSnapshot, error) {
	var r *RaceSnapshot
	return r, s.single(channel, &r)
}

// Odds returns the betting odds an odds:{id} channel holds now (nil before its snapshot), merged by
// market key (Business and Enterprise; since 2026-11-04).
func (s *Stream) Odds(channel string) (*Odds, error) {
	var o *Odds
	return o, s.single(channel, &o)
}

// Tracking returns what a tracking:{id} channel holds now (nil before its snapshot): the snapshot with
// every later ball frame appended, trackedEvent added by key, timelineEvent upserted or removed by key in
// Timeline (since 2026-11-13) and trackingStatus applied (Enterprise; since 2026-11-12).
func (s *Stream) Tracking(channel string) (*TrackingSnapshot, error) {
	var t *TrackingSnapshot
	return t, s.single(channel, &t)
}

// State returns a channel's state as decoded JSON: a list channel's fixtures ([]any, by id),
// or a fixture's / race's / odds / tracking object (nil when none).
func (s *Stream) State(channel string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isListChannel(channel) || isScoutChannel(channel) {
		held := s.lists[channel]
		ids := make([]int64, 0, len(held))
		for id := range held {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		out := make([]any, 0, len(ids))
		for _, id := range ids {
			out = append(out, deepCopy(held[id]))
		}
		return out
	}
	if v, ok := s.singles[channel]; ok && v != nil {
		return deepCopy(v)
	}
	return nil
}

func (s *Stream) single(channel string, into any) error {
	s.mu.Lock()
	raw, err := json.Marshal(s.singles[channel])
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// isScoutChannel: scoutScores and scoutScore:{id} (Business and Enterprise, 2026-12-16), held like a list: one entry per fixture id.
func isScoutChannel(ch string) bool {
	return ch == "scoutScores" || strings.HasPrefix(ch, "scoutScore:")
}

func isListChannel(ch string) bool {
	return ch == "livescores" || strings.HasPrefix(ch, "sport:") || strings.HasPrefix(ch, "league:") || strings.HasPrefix(ch, "team:")
}

// open mints a ticket, connects, waits for the welcome and subscribes.
func (s *Stream) open() (*websocket.Conn, error) {
	raw, err := s.c.do(s.ctx, request{method: http.MethodPost, path: "/v2/stream/ticket"})
	if err != nil {
		return nil, err
	}
	var ticket struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw.Body, &ticket); err != nil || ticket.Data.URL == "" {
		return nil, &DecodeError{Err: fmt.Errorf("ticket without url: %w", err), Body: raw.Body}
	}
	header := http.Header{}
	header.Set("User-Agent", s.c.userAgent)
	// permessage-deflate without context takeover, as the server offers it (unless NoCompression): the first
	// snapshot shrinks about tenfold and neither side keeps a window per connection. A server that declines it
	// gets plain frames.
	conn, resp, err := websocket.Dial(s.ctx, ticket.Data.URL, &websocket.DialOptions{
		HTTPClient:      s.c.httpClient,
		HTTPHeader:      header,
		CompressionMode: s.compress,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if s.ctx.Err() != nil {
			return nil, s.ctx.Err()
		}
		return nil, &ConnectionError{Err: err}
	}
	conn.SetReadLimit(maxFrameBytes)
	msg, err := s.readWithin(conn, silence(defaultHeartbeat))
	if err != nil {
		_ = conn.CloseNow()
		return nil, err
	}
	var welcome struct {
		Type        string  `json:"type"`
		Protocol    int     `json:"protocol"`
		HeartbeatMs float64 `json:"heartbeatMs"`
	}
	if json.Unmarshal(msg, &welcome) != nil || welcome.Type != "welcome" {
		_ = conn.CloseNow()
		return nil, &DecodeError{Err: errors.New("first frame is not a welcome"), Body: msg}
	}
	if welcome.Protocol != ProtocolVersion {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		return nil, fmt.Errorf("%w: %d, this client speaks %d", ErrProtocol, welcome.Protocol, ProtocolVersion)
	}
	s.heartbeat = defaultHeartbeat
	if welcome.HeartbeatMs > 0 {
		s.heartbeat = time.Duration(welcome.HeartbeatMs * float64(time.Millisecond))
	}
	if !s.deliver(Frame{Type: "welcome", Raw: msg, Value: mustDecode("welcome", msg)}) {
		_ = conn.CloseNow()
		return nil, s.ctx.Err()
	}
	s.mu.Lock()
	s.conn = conn
	subs := s.subscribeFrames()
	s.mu.Unlock()
	for _, f := range subs {
		if err := s.send(conn, f); err != nil {
			_ = conn.CloseNow()
			return nil, &ConnectionError{Err: err}
		}
	}
	return conn, nil
}

// subscribeFrames is every channel's subscribe for a new connection, with lastSeq where one is held; the caller holds
// the lock. A channel with a gap no full state has closed yet resumes from before it, so that the replay brings the
// missed frames too.
func (s *Stream) subscribeFrames() []map[string]any {
	var subs []map[string]any
	for _, ch := range s.channels {
		if g := s.gaps[ch]; g != nil {
			delete(s.gaps, ch)
			if g.held {
				s.lastSeq[ch] = g.resume
			} else {
				delete(s.lastSeq, ch)
			}
		}
		f := map[string]any{"type": "subscribe", "channel": ch}
		if seq, ok := s.lastSeq[ch]; ok {
			f["lastSeq"] = seq
		}
		subs = append(subs, f)
	}
	return subs
}

// needState notes that ch needs its full state and says whether to ask for it: one request at a time, again when it
// stays unanswered.
func (s *Stream) needState(ch string, last int64, held bool) bool {
	g := s.gaps[ch]
	if g == nil {
		g = &gap{resume: last, held: held}
		s.gaps[ch] = g
	} else if time.Since(g.askedAt) < resyncRetry {
		return false
	}
	g.askedAt = time.Now()
	return true
}

func mustDecode(frameType string, raw []byte) any {
	v, err := decodeFrame(frameType, raw)
	if err != nil {
		return nil
	}
	return v
}

// readError classifies a read failure: the caller's cancellation, a fatal close, or a drop.
func (s *Stream) readError(err error) error {
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	var ce websocket.CloseError
	if errors.As(err, &ce) {
		if ce.Code == closePolicy && ce.Reason != "invalid ticket" {
			return &StreamClosedError{Code: int(ce.Code), Reason: ce.Reason}
		}
		return &dropError{code: ce.Code, err: err}
	}
	return &ConnectionError{Err: err}
}

type dropError struct {
	code websocket.StatusCode
	err  error
	// silent: the connection brought nothing for 2.5 heartbeats (no close came).
	silent bool
}

func (e *dropError) Error() string { return "sportsapi: stream dropped: " + e.err.Error() }

// fatal says whether err ends the stream for good: a ticket refused for the key or the account
// (401, 402 free_trial_ended, 403, a 429 other than rate_limited — the quota is used up) would be
// refused again on every reconnect.
func fatal(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden:
			return true
		case http.StatusTooManyRequests:
			return apiErr.Code != "rate_limited" && apiErr.Code != ""
		}
		return false
	}
	var sc *StreamClosedError
	return errors.As(err, &sc) || errors.Is(err, ErrProtocol) || errors.Is(err, ErrNoAPIKey)
}

func (s *Stream) send(conn *websocket.Conn, frame map[string]any) error {
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, b)
}

// deliver hands a frame to the reader; false when the stream is ending.
func (s *Stream) deliver(f Frame) bool {
	select {
	case s.frames <- f:
		return true
	case <-s.ctx.Done():
		return false
	}
}

// run reads the connection, then reconnects until a fatal error, Close or the context ends.
func (s *Stream) run(conn *websocket.Conn) {
	var final error
	attempt := 0
	for {
		err := s.read(conn)
		s.mu.Lock()
		s.conn = nil
		s.mu.Unlock()
		_ = conn.CloseNow()
		downSince := time.Now()
		if s.ctx.Err() != nil || fatal(err) {
			if s.ctx.Err() == nil {
				final = err
			}
			break
		}
		conn = nil
		for conn == nil {
			wait := reconnectWait(err, attempt, s.backoff)
			attempt++
			t := time.NewTimer(wait)
			select {
			case <-s.ctx.Done():
				t.Stop()
			case <-t.C:
			}
			if s.ctx.Err() != nil {
				break
			}
			conn, err = s.open()
			if err != nil && fatal(err) {
				break
			}
		}
		if conn == nil {
			if s.ctx.Err() == nil {
				final = err
			}
			break
		}
		attempt = 0
		if s.onBack != nil {
			s.onBack(time.Since(downSince))
		}
	}
	s.mu.Lock()
	if !s.closed {
		s.err = final
	}
	s.mu.Unlock()
	s.cancel()
	close(s.frames)
}

// readWithin reads one message, or fails with a silent dropError when none comes within d (the connection is
// then closed: the websocket package closes it when a read's context ends).
func (s *Stream) readWithin(conn *websocket.Conn, d time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(s.ctx, d)
	defer cancel()
	_, msg, err := conn.Read(ctx)
	if err != nil {
		if s.ctx.Err() == nil && ctx.Err() != nil {
			return nil, &dropError{err: fmt.Errorf("no frame for %v", d), silent: true}
		}
		return nil, s.readError(err)
	}
	return msg, nil
}

// read handles frames until the connection ends, or until it brings nothing for 2.5 heartbeats.
func (s *Stream) read(conn *websocket.Conn) error {
	for {
		msg, err := s.readWithin(conn, silence(s.heartbeat))
		if err != nil {
			return err
		}
		f, resync := s.handle(msg)
		if resync != "" {
			_ = s.send(conn, map[string]any{"type": "resync", "channel": resync})
		}
		if !s.deliver(f) {
			return s.ctx.Err()
		}
	}
}

// envelope is the part of every frame the stream reads to keep its state.
type envelope struct {
	Type    string          `json:"type"`
	Channel string          `json:"channel"`
	Seq     *int64          `json:"seq"`
	ID      *int64          `json:"id"`
	Data    json.RawMessage `json:"data"`
	Changes json.RawMessage `json:"changes"`
	Session json.RawMessage `json:"session"`
	Results json.RawMessage `json:"results"`
	// raceSessions frames (race:{id}, protocol 5).
	Sessions json.RawMessage `json:"sessions"`
	// odds frames (odds:{id}, 2026-11-04).
	UpdatedAt json.RawMessage `json:"updatedAt"`
	Markets   json.RawMessage `json:"markets"`
	Removed   json.RawMessage `json:"removed"`
	// An odds frame's age mark; nil from a server that does not send it.
	Stale      *bool   `json:"stale"`
	StaleSince *string `json:"staleSince"`
	// scoutScore frames (scoutScores / scoutScore:{id}, Business and Enterprise, 2026-12-16).
	ScoutScore json.RawMessage `json:"scoutScore"`
}

// handle updates seqs and state from one frame; it returns the frame and the channel to
// resync ("" for none).
func (s *Stream) handle(msg []byte) (Frame, string) {
	var e envelope
	if err := json.Unmarshal(msg, &e); err != nil {
		return Frame{Type: "", Raw: msg}, ""
	}
	f := Frame{Type: e.Type, Channel: e.Channel, Seq: e.Seq, Raw: msg, Value: mustDecode(e.Type, msg)}
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := e.Channel
	if ch == "" || !slices.Contains(s.channels, ch) {
		return f, ""
	}
	if strings.HasSuffix(strings.ToLower(e.Type), "snapshot") {
		delete(s.gaps, ch)
	}
	resync := ""
	if e.Seq != nil {
		last, held := s.lastSeq[ch]
		// The source brought a removed fixture back (since 2026-12-16). A list gets it again in its fixture frame; a
		// fixture channel holds nil, which deltas cannot merge into, so it needs its full state.
		restored := e.Type == "restored" && strings.HasPrefix(ch, "fixture:")
		missing := restored || s.gaps[ch] != nil || (held && *e.Seq != last+1)
		if e.Type != "snapshot" && e.Type != "subscribed" && missing && s.needState(ch, last, held) {
			resync = ch
		}
		s.lastSeq[ch] = *e.Seq
	}
	list := isListChannel(ch)
	scout := isScoutChannel(ch)
	switch e.Type {
	case "scoutSnapshot":
		// The scout channels' state (no seq: the subscribed frame just before it gave it).
		// scoutScores: ScoutScoreEntry[]; scoutScore:{id}: one entry or null.
		if scout {
			var items []map[string]any
			if json.Unmarshal(e.Data, &items) != nil {
				var one map[string]any
				if json.Unmarshal(e.Data, &one) == nil && one != nil {
					items = []map[string]any{one}
				}
			}
			held := map[int64]map[string]any{}
			for _, it := range items {
				if id, ok := numID(it["id"]); ok {
					held[id] = it
				}
			}
			s.lists[ch] = held
		}
	case "snapshot":
		if scout {
			// Never sent on the scout channels (their state is a scoutSnapshot).
			break
		}
		if list {
			var items []map[string]any
			_ = json.Unmarshal(e.Data, &items)
			held := map[int64]map[string]any{}
			for _, it := range items {
				if id, ok := numID(it["id"]); ok {
					held[id] = it
				}
			}
			s.lists[ch] = held
		} else {
			var obj map[string]any
			_ = json.Unmarshal(e.Data, &obj)
			s.singles[ch] = obj
		}
	case "fixture":
		if list && e.ID != nil {
			var obj map[string]any
			if json.Unmarshal(e.Data, &obj) == nil && obj != nil {
				if s.lists[ch] == nil {
					s.lists[ch] = map[int64]map[string]any{}
				}
				s.lists[ch][*e.ID] = obj
			}
		}
	case "removed":
		// The source deleted the fixture (since 2026-12-14): it leaves a list; a fixture channel holds nothing.
		if list && e.ID != nil {
			delete(s.lists[ch], *e.ID)
		} else if strings.HasPrefix(ch, "fixture:") {
			s.singles[ch] = nil
		}
	case "delta":
		var changes map[string]any
		if json.Unmarshal(e.Changes, &changes) != nil || e.ID == nil {
			break
		}
		if list {
			if cur := s.lists[ch][*e.ID]; cur != nil {
				MergePatch(cur, changes)
				if st, _ := cur["status"].(map[string]any); st != nil {
					if t, _ := st["type"].(string); !liveTypes[t] {
						delete(s.lists[ch], *e.ID)
					}
				}
			}
		} else if cur := s.singles[ch]; cur != nil {
			MergePatch(cur, changes)
		}
	case "race":
		if cur := s.singles[ch]; cur != nil {
			var race any
			_ = json.Unmarshal(e.Data, &race)
			cur["race"] = race
		}
	case "raceSessions":
		if cur := s.singles[ch]; cur != nil {
			var sessions any
			_ = json.Unmarshal(e.Sessions, &sessions)
			cur["sessions"] = sessions
		}
	case "raceResults":
		if cur := s.singles[ch]; cur != nil {
			var session, results any
			_ = json.Unmarshal(e.Session, &session)
			_ = json.Unmarshal(e.Results, &results)
			cur["session"], cur["results"] = session, results
		}
	case "odds":
		if cur := s.singles[ch]; cur != nil {
			var updatedAt any
			var markets []any
			var removed []string
			_ = json.Unmarshal(e.UpdatedAt, &updatedAt)
			_ = json.Unmarshal(e.Markets, &markets)
			_ = json.Unmarshal(e.Removed, &removed)
			MergeOdds(cur, updatedAt, markets, removed)
			if e.Stale != nil {
				cur["stale"], cur["staleSince"] = *e.Stale, nil
				if e.StaleSince != nil {
					cur["staleSince"] = *e.StaleSince
				}
			}
		}
	case "scoutScore":
		if scout && e.ID != nil {
			var score map[string]any
			_ = json.Unmarshal(e.ScoutScore, &score)
			if score == nil {
				delete(s.lists[ch], *e.ID)
			} else {
				if s.lists[ch] == nil {
					s.lists[ch] = map[int64]map[string]any{}
				}
				var sport any
				var frame map[string]any
				if json.Unmarshal(msg, &frame) == nil {
					sport = frame["sport"]
				}
				s.lists[ch][*e.ID] = map[string]any{"id": *e.ID, "sport": sport, "scoutScore": score}
			}
		}
	case "ball", "trackedEvent", "timelineEvent", "trackingStatus", "scoutSpots", "rallyEvent":
		// tracking:{id} (2026-11-12). Its lists are in arrival order: after a gap they wait for the full state (or
		// the replay).
		if cur := s.singles[ch]; cur != nil && s.gaps[ch] == nil {
			var frame map[string]any
			if json.Unmarshal(msg, &frame) == nil {
				MergeTracking(cur, frame)
			}
		}
	}
	return f, resync
}

func numID(v any) (int64, bool) {
	f, ok := v.(float64)
	return int64(f), ok
}

func deepCopy(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
