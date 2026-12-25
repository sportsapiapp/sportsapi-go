package testnet

import (
	"context"
	"errors"
	"net"
	"testing"
)

// The guard's own test dials nothing: a stand-in takes the place of the real dialer.
func TestDialContext(t *testing.T) {
	dialled := ""
	g := &guard{allowed: "api.allowed.example", dial: func(_ context.Context, _, addr string) (net.Conn, error) {
		dialled = addr
		return nil, nil
	}}
	for _, addr := range []string{"api.example.com:443", "192.0.2.1:443", "localhost.example.com:80"} {
		if _, err := g.dialContext(context.Background(), "tcp", addr); !errors.Is(err, ErrRefused) || dialled != "" {
			t.Errorf("%s: err %v, dialled %q", addr, err, dialled)
		}
	}
	if len(g.tries) != 3 {
		t.Errorf("tries %v", g.tries)
	}
	for _, addr := range []string{"127.0.0.1:1", "[::1]:1", "localhost:1", "api.allowed.example:443"} {
		if _, err := g.dialContext(context.Background(), "tcp", addr); err != nil || dialled != addr {
			t.Errorf("%s: err %v, dialled %q", addr, err, dialled)
		}
	}
}
