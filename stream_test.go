package sportsapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// wsServer serves the ticket route and the WebSocket; script runs once per connection with
// its number (1, 2, …).
type wsServer struct {
	srv     *httptest.Server
	mu      sync.Mutex
	conns   int
	got     []map[string]any // client frames, every connection
	tickets int
	// heartbeatMs is what the welcome announces (default 30000).
	heartbeatMs int
}

func newWSServer(t *testing.T, ticketStatus int, script func(n int, conn *websocket.Conn, s *wsServer)) *wsServer {
	t.Helper()
	ws := &wsServer{}
	ws.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/stream/ticket" {
			ws.mu.Lock()
			ws.tickets++
			ws.mu.Unlock()
			if ticketStatus != 200 {
				writeJSON(w, ticketStatus, `{"error":{"code":"ws_not_available","message":"no"}}`)
				return
			}
			writeJSON(w, 200, `{"data":{"ticket":"t","url":"ws://`+r.Host+`/?ticket=t","expiresInSeconds":30}}`)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ws.mu.Lock()
		ws.conns++
		n := ws.conns
		hb := ws.heartbeatMs
		ws.mu.Unlock()
		if hb == 0 {
			hb = 30000
		}
		ws.send(conn, fmt.Sprintf(`{"type":"welcome","protocol":5,"heartbeatMs":%d,"maxChannels":50,"replay":true}`, hb))
		script(n, conn, ws)
	}))
	t.Cleanup(ws.srv.Close)
	return ws
}

func (ws *wsServer) send(conn *websocket.Conn, frame string) {
	_ = conn.Write(context.Background(), websocket.MessageText, []byte(frame))
}

// recv reads one client frame and records it.
func (ws *wsServer) recv(conn *websocket.Conn) map[string]any {
	_, b, err := conn.Read(context.Background())
	if err != nil {
		return nil
	}
	var f map[string]any
	_ = json.Unmarshal(b, &f)
	ws.mu.Lock()
	ws.got = append(ws.got, f)
	ws.mu.Unlock()
	return f
}

func (ws *wsServer) client() *Client {
	return NewClient(WithAPIKey("k"), WithBaseURL(ws.srv.URL), withBackoff(noWait))
}

func fixtureJSON(id, home int) string {
	return fmt.Sprintf(`{"id":%d,"sport":"football","status":{"type":"inprogress"},"homeScore":{"current":%d,"periods":{}},"awayScore":{"current":0,"periods":{}}}`, id, home)
}

func waitFor(t *testing.T, s *Stream, frameType string) Frame {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-s.Frames():
			if !ok {
				t.Fatalf("stream ended (%v) before a %s frame", s.Err(), frameType)
			}
			if f.Type == frameType {
				return f
			}
		case <-timeout:
			t.Fatalf("no %s frame", frameType)
		}
	}
}

func TestStreamListState(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		sub := ws.recv(conn)
		if sub["type"] != "subscribe" || sub["channel"] != "livescores" {
			return
		}
		ws.send(conn, `{"type":"snapshot","channel":"livescores","seq":100,"ts":1,"data":[`+fixtureJSON(1, 0)+`,`+fixtureJSON(2, 1)+`]}`)
		ws.send(conn, `{"type":"fixture","channel":"livescores","seq":101,"ts":1,"id":3,"sport":"football","data":`+fixtureJSON(3, 0)+`}`)
		ws.send(conn, `{"type":"delta","channel":"livescores","seq":102,"ts":1,"id":1,"sport":"football","changes":{"homeScore":{"current":1,"periods":{"period1":1}}}}`)
		ws.send(conn, `{"type":"delta","channel":"livescores","seq":103,"ts":1,"id":2,"sport":"football","changes":{"status":{"type":"finished"},"clock":null}}`)
		ws.send(conn, `{"type":"delta","channel":"livescores","seq":104,"ts":1,"id":99,"sport":"football","changes":{"homeScore":{"current":5}}}`)
		ws.send(conn, `{"type":"ping","ts":1}`)
		ws.recv(conn) // until the client closes
	})
	s, err := ws.client().Stream(context.Background(), []string{"livescores"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	d := waitFor(t, s, "snapshot")
	if _, ok := d.Value.(*WsSnapshot); !ok {
		t.Errorf("snapshot value %T", d.Value)
	}
	waitFor(t, s, "ping")
	fx, err := s.Fixtures("livescores")
	if err != nil {
		t.Fatal(err)
	}
	if len(fx) != 2 || fx[0].ID != 1 || fx[1].ID != 3 {
		t.Fatalf("held %+v", fx)
	}
	if *fx[0].HomeScore.Current != 1 || fx[0].HomeScore.Periods["period1"] != 1 {
		t.Errorf("delta not merged: %+v", fx[0].HomeScore)
	}
	if err := s.Close(); err != nil {
		t.Log(err)
	}
	for range s.Frames() {
	}
	if s.Err() != nil {
		t.Errorf("Err after Close = %v", s.Err())
	}
}

func TestStreamRemovedFrameDropsTheFixture(t *testing.T) {
	// The source deleted the fixture (2026-12-14): it leaves a list; its fixture channel holds nothing.
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"livescores","seq":10,"ts":1,"data":[`+fixtureJSON(1, 0)+`,`+fixtureJSON(2, 0)+`]}`)
		ws.send(conn, `{"type":"snapshot","channel":"fixture:2","seq":5,"ts":1,"data":`+fixtureJSON(2, 0)+`}`)
		ws.send(conn, `{"type":"removed","channel":"livescores","seq":11,"ts":1,"id":2,"sport":"football","reason":"source_removed"}`)
		ws.send(conn, `{"type":"removed","channel":"fixture:2","seq":6,"ts":1,"id":2,"sport":"football","reason":"source_removed"}`)
		ws.send(conn, `{"type":"ping","ts":1}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"livescores", "fixture:2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	f := waitFor(t, s, "removed")
	if v, ok := f.Value.(*WsRemoved); !ok || v.ID != 2 {
		t.Errorf("removed value %T %+v", f.Value, f.Value)
	}
	waitFor(t, s, "ping")
	fx, err := s.Fixtures("livescores")
	if err != nil {
		t.Fatal(err)
	}
	if len(fx) != 1 || fx[0].ID != 1 {
		t.Fatalf("held %+v", fx)
	}
	one, err := s.Fixture("fixture:2")
	if err != nil {
		t.Fatal(err)
	}
	if one != nil {
		t.Errorf("fixture:2 still held: %+v", one)
	}
}

func TestStreamRestoredFrameRebuildsTheFixture(t *testing.T) {
	// The source brought it back (2026-12-16): a fixture channel resyncs; a list waits for its fixture frame.
	asked := make(chan map[string]any, 1)
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"livescores","seq":10,"ts":1,"data":[`+fixtureJSON(1, 0)+`,`+fixtureJSON(2, 0)+`]}`)
		ws.send(conn, `{"type":"snapshot","channel":"fixture:2","seq":5,"ts":1,"data":`+fixtureJSON(2, 0)+`}`)
		ws.send(conn, `{"type":"removed","channel":"livescores","seq":11,"ts":1,"id":2,"sport":"football","reason":"source_removed"}`)
		ws.send(conn, `{"type":"removed","channel":"fixture:2","seq":6,"ts":1,"id":2,"sport":"football","reason":"source_removed"}`)
		ws.send(conn, `{"type":"restored","channel":"livescores","seq":12,"ts":1,"id":2,"sport":"football"}`)
		ws.send(conn, `{"type":"restored","channel":"fixture:2","seq":7,"ts":1,"id":2,"sport":"football"}`)
		asked <- ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"fixture:2","seq":8,"ts":1,"data":`+fixtureJSON(2, 0)+`}`)
		ws.send(conn, `{"type":"fixture","channel":"livescores","seq":13,"ts":1,"id":2,"sport":"football","data":`+fixtureJSON(2, 0)+`}`)
		ws.send(conn, `{"type":"ping","ts":1}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"livescores", "fixture:2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "ping")
	if f := <-asked; f["type"] != "resync" || f["channel"] != "fixture:2" {
		t.Errorf("after restored the client sent %v, want a resync of fixture:2", f)
	}
	one, err := s.Fixture("fixture:2")
	if err != nil || one == nil || one.ID != 2 {
		t.Errorf("fixture:2 not rebuilt: %+v %v", one, err)
	}
	fx, err := s.Fixtures("livescores")
	if err != nil || len(fx) != 2 {
		t.Errorf("livescores %+v %v", fx, err)
	}
}

// A frame is skipped (11, the away goal) and the connection dies before the resync is answered: the reconnect resumes
// from before the gap, so the replay fills it (2026-12-24).
func TestStreamGapThenCutResumesBeforeTheGap(t *testing.T) {
	second := make(chan map[string]any, 1)
	extra := make(chan map[string]any, 1)
	delta := func(seq int, side string, goals int) string {
		return fmt.Sprintf(`{"type":"delta","channel":"fixture:7","seq":%d,"ts":1,"id":7,"sport":"football","changes":{"%s":{"current":%d}}}`, seq, side, goals)
	}
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		sub := ws.recv(conn)
		if n == 1 {
			ws.send(conn, `{"type":"snapshot","channel":"fixture:7","seq":10,"ts":1,"data":`+fixtureJSON(7, 0)+`}`)
			ws.send(conn, delta(12, "homeScore", 1))
			ws.send(conn, delta(13, "homeScore", 2))
			if f := ws.recv(conn); f["type"] != "resync" || f["channel"] != "fixture:7" {
				t.Errorf("after the gap the client sent %v, want a resync", f)
			}
			_ = conn.Close(websocket.StatusGoingAway, "restart")
			return
		}
		second <- sub
		ws.send(conn, delta(11, "awayScore", 1))
		ws.send(conn, delta(12, "homeScore", 1))
		ws.send(conn, delta(13, "homeScore", 2))
		ws.send(conn, `{"type":"subscribed","channel":"fixture:7","seq":13,"ts":1,"replayed":3}`)
		extra <- ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"fixture:7"}, &StreamOptions{backoff: noWait})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, "subscribed")
	if sub := <-second; sub["lastSeq"] != float64(10) {
		t.Errorf("resubscribe %v, want lastSeq 10", sub)
	}
	f, err := s.Fixture("fixture:7")
	if err != nil || f == nil || *f.HomeScore.Current != 2 || *f.AwayScore.Current != 1 {
		t.Errorf("fixture state %+v %v", f, err)
	}
	_ = s.Close()
	if f := <-extra; f != nil {
		t.Errorf("the replay is no gap, but the client sent %v", f)
	}
}

// handleAll feeds frames to a stream's state without a connection; it returns the resyncs asked for.
func handleAll(s *Stream, frames ...string) int {
	n := 0
	for _, f := range frames {
		if _, resync := s.handle([]byte(f)); resync != "" {
			n++
		}
	}
	return n
}

func TestStreamStateAfterAGap(t *testing.T) {
	stateOnly := func(channel string) *Stream {
		return &Stream{channels: []string{channel}, lastSeq: map[string]int64{}, gaps: map[string]*gap{}, lists: map[string]map[int64]map[string]any{}, singles: map[string]map[string]any{}}
	}
	// A restored fixture cut off before its snapshot is asked for again after the reconnect.
	s := stateOnly("fixture:2")
	restored := `{"type":"restored","channel":"fixture:2","seq":6,"ts":1,"id":2,"sport":"football"}`
	if n := handleAll(s, `{"type":"snapshot","channel":"fixture:2","seq":5,"ts":1,"data":null}`, restored); n != 1 {
		t.Errorf("%d resyncs, want 1", n)
	}
	if sub := s.subscribeFrames()[0]; sub["lastSeq"] != int64(5) {
		t.Errorf("resubscribe %v, want lastSeq 5", sub)
	}
	if n := handleAll(s, restored); n != 1 {
		t.Errorf("%d resyncs after the replay, want 1", n)
	}
	// An unanswered resync is asked again; a tracking channel (lists in arrival order) waits for its snapshot.
	s = stateOnly("tracking:7")
	ball := func(seq int) string {
		return fmt.Sprintf(`{"type":"ball","channel":"tracking:7","seq":%d,"ts":1,"id":7,"sport":"tennis","frame":{"at":"t","x":%d,"y":0}}`, seq, seq)
	}
	if n := handleAll(s, `{"type":"snapshot","channel":"tracking:7","seq":1,"ts":1,"data":{"fixtureId":7,"ball":[],"events":[]}}`, ball(3), ball(4)); n != 1 {
		t.Errorf("%d resyncs, want one outstanding", n)
	}
	s.gaps["tracking:7"].askedAt = time.Now().Add(-resyncRetry)
	if n := handleAll(s, ball(5)); n != 1 {
		t.Errorf("%d resyncs, want it asked again", n)
	}
	handleAll(s, `{"type":"snapshot","channel":"tracking:7","seq":5,"ts":1,"data":{"fixtureId":7,"ball":[{"at":"t","x":2,"y":0}],"events":[]}}`, ball(6))
	if got, err := s.Tracking("tracking:7"); err != nil || len(got.Ball) != 2 {
		t.Errorf("ball %+v %v, want the snapshot's and the next", got, err)
	}
}

// A connection cut without a close frame (the client sees 1006, as when a proxy or the network drops it)
// reconnects with a fresh ticket and the last seq.
func TestStreamCutWithoutCloseFrameReconnectsWithLastSeq(t *testing.T) {
	second := make(chan map[string]any, 1)
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		sub := ws.recv(conn)
		if n == 1 {
			ws.send(conn, `{"type":"snapshot","channel":"fixture:7","seq":42,"ts":1,"data":`+fixtureJSON(7, 0)+`}`)
			time.Sleep(50 * time.Millisecond)
			_ = conn.CloseNow()
			return
		}
		second <- sub
		ws.send(conn, `{"type":"subscribed","channel":"fixture:7","seq":42,"ts":1,"replayed":0}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"fixture:7"}, &StreamOptions{backoff: noWait})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "subscribed")
	if sub := <-second; sub["lastSeq"] != float64(42) {
		t.Errorf("resubscribe %v, want lastSeq 42", sub)
	}
	ws.mu.Lock()
	tickets := ws.tickets
	ws.mu.Unlock()
	if tickets != 2 {
		t.Errorf("tickets %d, want 2", tickets)
	}
}

func TestStreamHandsOnAnEndedChannelsError(t *testing.T) {
	const message = "Premium odds ended on 27 December 2026."
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.recv(conn)
		for _, f := range []string{
			`{"type":"unsubscribed","channel":"premiumOdds:live","ts":1}`,
			`{"type":"error","code":"premium_odds_ended","message":"` + message + `","channel":"premiumOdds:live","ts":1}`,
			`{"type":"snapshot","channel":"livescores","seq":1,"ts":1,"data":[]}`,
		} {
			_ = conn.Write(context.Background(), websocket.MessageText, []byte(f))
		}
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"premiumOdds:live", "livescores"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	told := false
	for f := range s.Frames() {
		if f.Type == "error" {
			told = strings.Contains(string(f.Raw), "premium_odds_ended") && strings.Contains(string(f.Raw), message)
		}
		if f.Type == "snapshot" {
			break
		}
	}
	if !told || s.Err() != nil {
		t.Errorf("told %v, Err = %v", told, s.Err())
	}
}

func TestStreamFatalClose(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		_ = conn.Close(websocket.StatusPolicyViolation, "api key revoked or account inactive")
	})
	s, err := ws.client().Stream(context.Background(), []string{"livescores"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range s.Frames() {
	}
	var sc *StreamClosedError
	if !errors.As(s.Err(), &sc) || !strings.Contains(sc.Reason, "revoked") {
		t.Errorf("Err = %v", s.Err())
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.conns != 1 {
		t.Errorf("%d connections, want no reconnect", ws.conns)
	}
}

func TestStreamInvalidTicketReconnects(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		if n == 1 {
			_ = conn.Close(websocket.StatusPolicyViolation, "invalid ticket")
			return
		}
		ws.send(conn, `{"type":"snapshot","channel":"livescores","seq":1,"ts":1,"data":[]}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"livescores"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "snapshot")
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.conns != 2 || ws.tickets != 2 {
		t.Errorf("%d connections, %d tickets", ws.conns, ws.tickets)
	}
}

func TestStreamTicketForbidden(t *testing.T) {
	ws := newWSServer(t, 403, nil)
	_, err := ws.client().Stream(context.Background(), []string{"livescores"}, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("err = %v", err)
	}
}

func TestStreamProtocolMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/stream/ticket" {
			writeJSON(w, 200, `{"data":{"url":"ws://`+r.Host+`/?ticket=t"}}`)
			return
		}
		conn, _ := websocket.Accept(w, r, nil)
		_ = conn.Write(context.Background(), websocket.MessageText, []byte(`{"type":"welcome","protocol":6}`))
		_, _, _ = conn.Read(context.Background())
	}))
	defer srv.Close()
	_, err := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL)).Stream(context.Background(), nil, nil)
	if !errors.Is(err, ErrProtocol) {
		t.Errorf("err = %v", err)
	}
}

func TestStreamNegotiatesDeflate(t *testing.T) {
	offer := streamOffer(t, nil)
	if !strings.Contains(offer, "permessage-deflate") || !strings.Contains(offer, "client_no_context_takeover") || !strings.Contains(offer, "server_no_context_takeover") {
		t.Errorf("offer = %q", offer)
	}
}

func TestStreamNoCompressionOffersNoExtension(t *testing.T) {
	if offer := streamOffer(t, &StreamOptions{NoCompression: true}); offer != "" {
		t.Errorf("offer = %q, want none", offer)
	}
}

// streamOffer opens a stream against a server that accepts deflate, checks that a snapshot above the
// compression threshold arrives and parses, and returns the client's Sec-WebSocket-Extensions offer.
func streamOffer(t *testing.T, opts *StreamOptions) string {
	t.Helper()
	offers := make(chan string, 1)
	var sent []string
	for id := 1; id <= 40; id++ {
		sent = append(sent, fixtureJSON(id, id%5))
	}
	snapshot := `{"type":"snapshot","channel":"livescores","seq":1,"ts":1,"data":[` + strings.Join(sent, ",") + `]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/stream/ticket" {
			writeJSON(w, 200, `{"data":{"url":"ws://`+r.Host+`/?ticket=t"}}`)
			return
		}
		offers <- r.Header.Get("Sec-WebSocket-Extensions")
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionNoContextTakeover})
		if err != nil {
			return
		}
		ctx := context.Background()
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":5,"heartbeatMs":30000,"maxChannels":50,"replay":true}`))
		_, _, _ = conn.Read(ctx) // subscribe
		_ = conn.Write(ctx, websocket.MessageText, []byte(snapshot))
		_, _, _ = conn.Read(ctx) // until the client closes
	}))
	defer srv.Close()
	s, err := NewClient(WithAPIKey("k"), WithBaseURL(srv.URL), withBackoff(noWait)).Stream(context.Background(), []string{"livescores"}, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	offer := <-offers
	if len(snapshot) <= 512 {
		t.Fatalf("snapshot of %d bytes is below the compression threshold", len(snapshot))
	}
	waitFor(t, s, "snapshot")
	fx, err := s.Fixtures("livescores")
	if err != nil {
		t.Fatal(err)
	}
	if len(fx) != 40 {
		t.Errorf("held %d fixtures from the snapshot", len(fx))
	}
	return offer
}

func TestStreamRaceState(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"race:5","seq":1,"ts":1,"data":{"race":{"id":5,"name":"A"},"session":null,"results":[]}}`)
		ws.send(conn, `{"type":"race","channel":"race:5","seq":2,"ts":1,"id":5,"sport":"motorsport","data":{"id":5,"name":"B"}}`)
		ws.send(conn, `{"type":"raceResults","channel":"race:5","seq":3,"ts":1,"id":5,"sport":"motorsport","session":{"id":8},"results":[{"position":1}]}`)
		ws.send(conn, `{"type":"raceSessions","channel":"race:5","seq":4,"ts":1,"id":5,"sport":"motorsport","sessions":[{"id":8}]}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"race:5"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "raceSessions")
	st, _ := s.State("race:5").(map[string]any)
	race, _ := st["race"].(map[string]any)
	results, _ := st["results"].([]any)
	sessions, _ := st["sessions"].([]any)
	if race["name"] != "B" || len(results) != 1 || st["session"] == nil || len(sessions) != 1 {
		t.Errorf("state %v", st)
	}
}

// An esports games list on fixture:{id} (since 2026-12-12): decoded as a WsGames, its seq counted (no resync), the held
// fixture left as it is.
func TestStreamGamesFrame(t *testing.T) {
	resynced := make(chan bool, 1)
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"fixture:7","seq":1,"ts":1,"data":{"id":7,"sport":"esports","status":{"type":"inprogress"},"homeScore":{"current":0,"periods":{}}}}`)
		ws.send(conn, `{"type":"games","channel":"fixture:7","seq":2,"ts":1,"id":7,"sport":"esports","games":[{"id":1,"number":1,"status":"finished","home":{"score":10,"periods":{"period1":7,"period2":3}},"away":{"score":13,"periods":{"period1":5,"period2":8}},"homeStartingSide":"ct"}]}`)
		ws.send(conn, `{"type":"delta","channel":"fixture:7","seq":3,"ts":1,"id":7,"sport":"esports","changes":{"homeScore":{"current":1}}}`)
		next := ws.recv(conn)
		resynced <- next["type"] == "resync"
	})
	s, err := ws.client().Stream(context.Background(), []string{"fixture:7"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := waitFor(t, s, "games")
	g, ok := f.Value.(*WsGames)
	if !ok || len(g.Games) != 1 || g.Games[0].Home.Periods["period1"] != 7 {
		t.Fatalf("games frame %#v", f.Value)
	}
	waitFor(t, s, "delta")
	st, _ := s.State("fixture:7").(map[string]any)
	home, _ := st["homeScore"].(map[string]any)
	if home["current"] != float64(1) {
		t.Errorf("state %v", st)
	}
	_ = s.Close()
	select {
	case r := <-resynced:
		if r {
			t.Error("a games frame made a seq gap")
		}
	case <-time.After(time.Second):
	}
}

// A frame type this client does not know (an additive one, e.g. pointByPoint for an older SDK): delivered with a nil
// Value, its seq counted (no resync), the stream kept open and the held fixture left as it is.
func TestStreamUnknownFrameType(t *testing.T) {
	resynced := make(chan bool, 1)
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"fixture:7","seq":1,"ts":1,"data":{"id":7,"sport":"tennis","status":{"type":"inprogress"},"homeScore":{"current":0,"periods":{}}}}`)
		ws.send(conn, `{"type":"someFutureFrame","channel":"fixture:7","seq":2,"ts":1,"id":7,"anything":{"nested":[1,2]}}`)
		ws.send(conn, `{"type":"delta","channel":"fixture:7","seq":3,"ts":1,"id":7,"sport":"tennis","changes":{"homeScore":{"current":1}}}`)
		next := ws.recv(conn)
		resynced <- next["type"] == "resync"
	})
	s, err := ws.client().Stream(context.Background(), []string{"fixture:7"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := waitFor(t, s, "someFutureFrame")
	if f.Value != nil {
		t.Fatalf("unknown frame decoded as %#v", f.Value)
	}
	waitFor(t, s, "delta")
	st, _ := s.State("fixture:7").(map[string]any)
	home, _ := st["homeScore"].(map[string]any)
	if home["current"] != float64(1) {
		t.Errorf("state %v", st)
	}
	_ = s.Close()
	select {
	case r := <-resynced:
		if r {
			t.Error("an unknown frame made a seq gap")
		}
	case <-time.After(time.Second):
	}
}

func TestTeamChannelIsAList(t *testing.T) {
	// team:{id} (2026-11-04) holds fixtures like league:{id}.
	for ch, want := range map[string]bool{"team:42": true, "league:17": true, "fixture:1": false, "race:3": false} {
		if got := isListChannel(ch); got != want {
			t.Errorf("isListChannel(%q) = %v, want %v", ch, got, want)
		}
	}
}

func TestStreamOddsState(t *testing.T) {
	// odds:{id} (2026-11-04): the snapshot is an Odds; odds frames merge by market key.
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.send(conn, `{"type":"snapshot","channel":"odds:7","seq":1,"ts":1,"data":{"fixtureId":7,"updatedAt":"t0","markets":[{"key":"winner","v":1},{"key":"total:2.5","v":1}]}}`)
		ws.send(conn, `{"type":"odds","channel":"odds:7","seq":2,"ts":1,"id":7,"sport":"football","updatedAt":"t1","markets":[{"key":"winner","v":2},{"key":"winner:live","v":1}],"removed":["total:2.5"],"stale":true,"staleSince":"t0"}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"odds:7"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "odds")
	st, _ := s.State("odds:7").(map[string]any)
	markets, _ := st["markets"].([]any)
	if st["updatedAt"] != "t1" || len(markets) != 2 {
		t.Fatalf("state %v", st)
	}
	first, _ := markets[0].(map[string]any)
	second, _ := markets[1].(map[string]any)
	if first["key"] != "winner" || first["v"] != float64(2) || second["key"] != "winner:live" {
		t.Errorf("markets %v", markets)
	}
	if st["stale"] != true || st["staleSince"] != "t0" {
		t.Errorf("stale %v %v", st["stale"], st["staleSince"])
	}
	if isListChannel("odds:7") {
		t.Error("odds:7 is not a list channel")
	}
}

func TestStreamScoutScoreState(t *testing.T) {
	// scoutScores / scoutScore:{id} (Business and Enterprise, 2026-12-16): one entry per fixture; a scoutScore frame replaces it,
	// null drops it; each channel has its own seq.
	resyncs := make(chan map[string]any, 2)
	proceed := make(chan struct{})
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		ws.recv(conn)
		score := func(p string) string {
			return `{"home":{"current":0,"period":3,"point":"` + p + `"},"away":{"current":0,"period":2,"point":"40"},"period":"period1","serving":"home","at":"t"}`
		}
		// The state: subscribed gives the seq, a seq-less scoutSnapshot the values (2026-12-16).
		ws.send(conn, `{"type":"subscribed","channel":"scoutScores","seq":3,"ts":1,"replayed":0}`)
		ws.send(conn, `{"type":"scoutSnapshot","channel":"scoutScores","ts":1,"data":[{"id":7,"sport":"tennis","scoutScore":`+score("30")+`},{"id":8,"sport":"tennis","scoutScore":`+score("0")+`}]}`)
		ws.send(conn, `{"type":"subscribed","channel":"scoutScore:7","seq":9,"ts":1,"replayed":0}`)
		ws.send(conn, `{"type":"scoutSnapshot","channel":"scoutScore:7","ts":1,"data":{"id":7,"sport":"tennis","scoutScore":`+score("30")+`}}`)
		ws.send(conn, `{"type":"scoutScore","channel":"scoutScores","seq":4,"ts":2,"id":7,"sport":"tennis","scoutScore":`+score("40")+`}`)
		ws.send(conn, `{"type":"scoutScore","channel":"scoutScores","seq":5,"ts":3,"id":8,"sport":"tennis","scoutScore":null}`)
		ws.send(conn, `{"type":"scoutScore","channel":"scoutScore:7","seq":10,"ts":3,"id":7,"sport":"tennis","scoutScore":`+score("40")+`}`)
		// A gap: one resync, answered by subscribed + scoutSnapshot; the frames then count on without another.
		<-proceed
		ws.send(conn, `{"type":"scoutScore","channel":"scoutScore:7","seq":13,"ts":4,"id":7,"sport":"tennis","scoutScore":`+score("A")+`}`)
		resyncs <- ws.recv(conn)
		ws.send(conn, `{"type":"subscribed","channel":"scoutScore:7","seq":13,"ts":5,"replayed":0}`)
		ws.send(conn, `{"type":"scoutSnapshot","channel":"scoutScore:7","ts":5,"data":{"id":7,"sport":"tennis","scoutScore":`+score("15")+`}}`)
		ws.send(conn, `{"type":"scoutScore","channel":"scoutScore:7","seq":14,"ts":6,"id":7,"sport":"tennis","scoutScore":`+score("30")+`}`)
		ws.send(conn, `{"type":"scoutScore","channel":"scoutScores","seq":6,"ts":6,"id":7,"sport":"tennis","scoutScore":`+score("30")+`}`)
		resyncs <- ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"scoutScores", "scoutScore:7"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "scoutScore")
	waitFor(t, s, "scoutScore")
	waitFor(t, s, "scoutScore")
	for _, ch := range []string{"scoutScores", "scoutScore:7"} {
		got, err := s.ScoutScores(ch)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].ID != 7 || got[0].ScoutScore.Home.Point == nil || *got[0].ScoutScore.Home.Point != "40" {
			t.Fatalf("%s: %+v", ch, got)
		}
	}
	if fx, _ := s.Fixtures("scoutScores"); len(fx) != 0 {
		t.Errorf("fixtures of a scout channel: %v", fx)
	}
	close(proceed)
	select {
	case r := <-resyncs:
		if r["type"] != "resync" || r["channel"] != "scoutScore:7" {
			t.Fatalf("after the gap: %v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no resync after the gap")
	}
	for range 3 {
		waitFor(t, s, "scoutScore")
	}
	got, err := s.ScoutScores("scoutScore:7")
	if err != nil || len(got) != 1 || *got[0].ScoutScore.Home.Point != "30" {
		t.Fatalf("after the resync: %+v %v", got, err)
	}
	select {
	case r := <-resyncs:
		t.Fatalf("a second frame after the resync: %v", r)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestStreamTrackingState(t *testing.T) {
	// tracking:{id} (2026-11-12): the snapshot is a TrackingSnapshot; ball frames append, tracked events
	// are added by key, a status updates the summary.
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		head := `"channel":"tracking:7","ts":1,"id":7,"sport":"tennis"`
		ws.send(conn, `{"type":"snapshot","channel":"tracking:7","seq":1,"ts":1,"data":{"fixtureId":7,"tracking":{"fixtureId":7,"final":false,"complete":false},"ball":[],"events":[{"key":"e1","type":"serve"}]}}`)
		ws.send(conn, `{"type":"ball",`+head+`,"seq":2,"frame":{"at":"t1","x":1,"y":2}}`)
		ws.send(conn, `{"type":"trackedEvent",`+head+`,"seq":3,"event":{"key":"e2","type":"point"}}`)
		ws.send(conn, `{"type":"trackedEvent",`+head+`,"seq":4,"event":{"key":"e1","type":"fault"}}`)
		ws.send(conn, `{"type":"trackingStatus",`+head+`,"seq":5,"final":true,"complete":false}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"tracking:7"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "trackingStatus")
	tr, err := s.Tracking("tracking:7")
	if err != nil || tr == nil {
		t.Fatalf("tracking %v %v", tr, err)
	}
	if len(tr.Ball) != 1 || len(tr.Events) != 2 || tr.Events[0].Type != "fault" || tr.Events[1].Key != "e2" {
		t.Errorf("tracking %+v", tr)
	}
	if tr.Tracking == nil || !tr.Tracking.Final || tr.Tracking.Complete {
		t.Errorf("summary %+v", tr.Tracking)
	}
	if isListChannel("tracking:7") {
		t.Error("tracking:7 is not a list channel")
	}
}

func TestMergeTrackingTimeline(t *testing.T) {
	// timelineEvent (2026-11-13): upsert by key in place or appended, remove by key.
	held := map[string]any{"timeline": []any{map[string]any{"key": "t1", "type": "dartThrow"}, map[string]any{"key": "t2", "type": "visit"}}}
	MergeTracking(held, map[string]any{"type": "timelineEvent", "op": "upsert", "key": "t1", "event": map[string]any{"key": "t1", "type": "checkout"}})
	MergeTracking(held, map[string]any{"type": "timelineEvent", "op": "upsert", "key": "t3", "event": map[string]any{"key": "t3", "type": "legWon"}})
	MergeTracking(held, map[string]any{"type": "timelineEvent", "op": "remove", "key": "t2", "event": nil})
	got := held["timeline"].([]any)
	if len(got) != 2 || got[0].(map[string]any)["type"] != "checkout" || got[1].(map[string]any)["key"] != "t3" {
		t.Errorf("timeline %v", got)
	}
	old := map[string]any{"tracking": nil, "ball": []any{}, "events": []any{}}
	MergeTracking(old, map[string]any{"type": "timelineEvent", "op": "upsert", "key": "x", "event": map[string]any{"key": "x"}})
	if got := old["timeline"].([]any); len(got) != 1 {
		t.Errorf("timeline %v", got)
	}
}

func TestStreamTrackingTimeline(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		head := `"channel":"tracking:8","ts":1,"id":8,"sport":"darts"`
		ws.send(conn, `{"type":"snapshot","channel":"tracking:8","seq":1,"ts":1,"data":{"fixtureId":8,"tracking":null,"ball":[],"events":[],"timeline":[{"key":"t1","type":"dartThrow"}]}}`)
		ws.send(conn, `{"type":"timelineEvent",`+head+`,"seq":2,"op":"upsert","key":"t2","event":{"key":"t2","type":"visit"}}`)
		ws.send(conn, `{"type":"timelineEvent",`+head+`,"seq":3,"op":"remove","key":"t1","event":null}`)
		ws.send(conn, `{"type":"trackingStatus",`+head+`,"seq":4,"final":true,"complete":false}`)
		ws.recv(conn)
	})
	s, err := ws.client().Stream(context.Background(), []string{"tracking:8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "trackingStatus")
	tr, err := s.Tracking("tracking:8")
	if err != nil || tr == nil {
		t.Fatalf("tracking %v %v", tr, err)
	}
	if len(tr.Timeline) != 1 || tr.Timeline[0].Key != "t2" || tr.Timeline[0].Type != "visit" {
		t.Errorf("timeline %+v", tr.Timeline)
	}
}

func TestMergeTrackingScoutSpots(t *testing.T) {
	// scoutSpots (2026-12-12, ice hockey): replaces the held set.
	held := map[string]any{"tracking": nil, "ball": []any{}, "events": []any{}, "spots": nil}
	set := map[string]any{"at": "2026-12-11T11:46:26.000Z", "spots": []any{map[string]any{"x": 85.0, "y": 27.0, "side": "away"}}}
	MergeTracking(held, map[string]any{"type": "scoutSpots", "spots": set})
	if got, ok := held["spots"].(map[string]any); !ok || got["at"] != set["at"] {
		t.Errorf("spots %v", held["spots"])
	}
}

func TestMergeTrackingRallyEvent(t *testing.T) {
	// rallyEvent (2026-12-13, table tennis): upsert by key, remove by key; no rally held starts one.
	held := map[string]any{"tracking": nil, "ball": []any{}, "events": []any{}}
	MergeTracking(held, map[string]any{"type": "rallyEvent", "op": "upsert", "key": "r1", "event": map[string]any{"key": "r1", "type": "bounce"}})
	MergeTracking(held, map[string]any{"type": "rallyEvent", "op": "upsert", "key": "r1", "event": map[string]any{"key": "r1", "type": "net"}})
	rally, _ := held["rally"].([]any)
	if len(rally) != 1 || rally[0].(map[string]any)["type"] != "net" {
		t.Fatalf("rally %v", held["rally"])
	}
	MergeTracking(held, map[string]any{"type": "rallyEvent", "op": "remove", "key": "r1", "event": nil})
	if rally, _ := held["rally"].([]any); len(rally) != 0 {
		t.Errorf("rally after remove %v", held["rally"])
	}
}

func TestMergeTrackingWithoutSummary(t *testing.T) {
	held := map[string]any{"tracking": nil, "ball": []any{}, "events": []any{}}
	MergeTracking(held, map[string]any{"type": "trackingStatus", "final": true, "complete": true})
	if held["tracking"] != nil {
		t.Errorf("tracking %v", held["tracking"])
	}
	MergeTracking(held, map[string]any{"type": "ball", "frame": map[string]any{"at": "t"}})
	if got := held["ball"].([]any); len(got) != 1 {
		t.Errorf("ball %v", got)
	}
}

func TestMergeOddsSkipsJunk(t *testing.T) {
	held := map[string]any{"markets": []any{"junk", map[string]any{"key": "a"}}}
	MergeOdds(held, "t", []any{map[string]any{"key": "b"}}, []string{"a"})
	if got := held["markets"].([]any); len(got) != 2 || got[1].(map[string]any)["key"] != "b" {
		t.Errorf("markets %v", got)
	}
}

func TestReconnectWaitRestartSkipsBackoff(t *testing.T) {
	backoff := func(int) time.Duration { return time.Second }
	restart := &dropError{code: closeServiceRestart, err: errors.New("server restarting; reconnect")}
	if w := reconnectWait(restart, 0, backoff); w > restartSpread {
		t.Fatalf("1012 after a welcome waited %v, want <= %v", w, restartSpread)
	}
	if w := reconnectWait(restart, 1, backoff); w != time.Second {
		t.Fatalf("1012 before a welcome waited %v, want the backoff", w)
	}
	limit := &dropError{code: closeTryAgainLater, err: errors.New("connection limit reached")}
	if w := reconnectWait(limit, 0, backoff); w != 30*time.Second {
		t.Fatalf("1013 waited %v, want 30s", w)
	}
	if w := reconnectWait(errors.New("eof"), 0, backoff); w != time.Second {
		t.Fatalf("a drop waited %v, want the backoff", w)
	}
}

// A connection that dies without a close (2026-11-14): silent for 2.5 heartbeats, it is dropped and opened
// again at once with the last seq, and OnReconnected is called.
func TestStreamDropsASilentConnection(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		if n == 1 {
			ws.send(conn, `{"type":"snapshot","channel":"fixture:5","seq":7,"ts":1,"data":`+fixtureJSON(5, 0)+`}`)
			// Then nothing: no ping, no close.
			ws.recv(conn)
			return
		}
		ws.send(conn, `{"type":"delta","channel":"fixture:5","seq":8,"ts":1,"id":5,"sport":"football","changes":{"homeScore":{"current":2}}}`)
		ws.recv(conn)
	})
	ws.heartbeatMs = 100
	var mu sync.Mutex
	var downs []time.Duration
	s, err := ws.client().Stream(context.Background(), []string{"fixture:5"}, &StreamOptions{
		backoff: func(int) time.Duration { return 5 * time.Second },
		OnReconnected: func(d time.Duration) {
			mu.Lock()
			downs = append(downs, d)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "snapshot")
	waitFor(t, s, "welcome")
	waitFor(t, s, "delta")
	ws.mu.Lock()
	second := ws.got[1]
	ws.mu.Unlock()
	if second["lastSeq"] != float64(7) {
		t.Fatalf("resubscribe %v, want lastSeq 7", second)
	}
	f, err := s.Fixture("fixture:5")
	if err != nil || f == nil || f.HomeScore.Current == nil || *f.HomeScore.Current != 2 {
		t.Fatalf("fixture %+v, %v", f, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(downs) != 1 || downs[0] > time.Second {
		t.Fatalf("OnReconnected %v", downs)
	}
}

func TestStreamKeepsAConnectionTheServerPings(t *testing.T) {
	ws := newWSServer(t, 200, func(n int, conn *websocket.Conn, ws *wsServer) {
		ws.recv(conn)
		for range 8 {
			time.Sleep(60 * time.Millisecond)
			ws.send(conn, `{"type":"ping","ts":1}`)
		}
		ws.send(conn, `{"type":"snapshot","channel":"livescores","seq":1,"ts":1,"data":[]}`)
		ws.recv(conn)
	})
	ws.heartbeatMs = 100
	s, err := ws.client().Stream(context.Background(), []string{"livescores"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	waitFor(t, s, "snapshot")
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if ws.conns != 1 {
		t.Fatalf("%d connections, want 1", ws.conns)
	}
}

func TestReconnectWaitSilentSkipsBackoff(t *testing.T) {
	backoff := func(int) time.Duration { return time.Second }
	silent := &dropError{err: errors.New("no frame"), silent: true}
	if w := reconnectWait(silent, 0, backoff); w != 0 {
		t.Fatalf("silent after a welcome waited %v, want 0", w)
	}
	if w := reconnectWait(silent, 1, backoff); w != time.Second {
		t.Fatalf("silent before a welcome waited %v, want the backoff", w)
	}
}
