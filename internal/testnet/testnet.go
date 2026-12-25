// Package testnet keeps this module's tests on the machine: TestMain of each package that opens connections runs through Main.
package testnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	// allowEnv names the hosts a run may reach, comma-separated: only the opt-in live test, by hand; no script sets it.
	allowEnv  = "TESTS_MAY_REACH_HOSTS"
	insideEnv = "TESTS_INSIDE_WALL"
	bwrap     = "/usr/bin/bwrap"
)

// ErrRefused is what a connection to another machine fails with in a test.
var ErrRefused = errors.New("tests stay on this machine (internal/testnet)")

type guard struct {
	mu      sync.Mutex
	tries   []string
	allowed string
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (g *guard) mayReach(host string) bool {
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		return true
	}
	for _, h := range strings.Split(g.allowed, ",") {
		if h != "" && strings.EqualFold(strings.TrimSpace(h), host) {
			return true
		}
	}
	return false
}

func (g *guard) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if g.mayReach(host) {
		return g.dial(ctx, network, addr)
	}
	g.mu.Lock()
	g.tries = append(g.tries, addr)
	g.mu.Unlock()
	return nil, fmt.Errorf("%w: %s", ErrRefused, addr)
}

// Main runs the tests with every HTTP and WebSocket connection to another machine refused, and fails the run when one was
// tried, even if the test swallowed the error. Where bubblewrap is installed the whole test binary also runs in a network
// namespace with nothing but a loopback.
func Main(m *testing.M) int {
	allowed := os.Getenv(allowEnv)
	if _, err := os.Stat(bwrap); err == nil && allowed == "" && os.Getenv(insideEnv) == "" {
		self, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, "testnet:", err)
			return 1
		}
		args := append([]string{bwrap, "--unshare-net", "--die-with-parent", "--dev-bind", "/", "/", "--", self}, os.Args[1:]...)
		err = syscall.Exec(bwrap, args, append(os.Environ(), insideEnv+"=1")) //nolint:gosec // the test binary itself
		fmt.Fprintln(os.Stderr, "testnet:", err)
		return 1
	}
	g := &guard{allowed: allowed, dial: (&net.Dialer{Timeout: 30 * time.Second}).DialContext}
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		fmt.Fprintln(os.Stderr, "testnet: http.DefaultTransport is not a *http.Transport")
		return 1
	}
	t.DialContext = g.dialContext
	t.Proxy = nil
	code := m.Run()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.tries) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: tests tried to leave the machine: %s\n", strings.Join(g.tries, ", "))
		return 1
	}
	return code
}
