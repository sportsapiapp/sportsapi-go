package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sportsapi "github.com/sportsapiapp/sportsapi-go/v2"
)

type fakeKeyring struct {
	m    map[string]string
	fail bool
}

func (k *fakeKeyring) Get(s, u string) (string, error) {
	v, ok := k.m[s+"/"+u]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}

func (k *fakeKeyring) Set(s, u, v string) error {
	if k.fail {
		return errors.New("no keychain")
	}
	k.m[s+"/"+u] = v
	return nil
}

func (k *fakeKeyring) Delete(s, u string) error { delete(k.m, s+"/"+u); return nil }

type run struct {
	code           int
	stdout, stderr string
}

func testApp(t *testing.T, srv *httptest.Server, env map[string]string) (*App, *fakeKeyring) {
	t.Helper()
	kr := &fakeKeyring{m: map[string]string{}}
	if env == nil {
		env = map[string]string{}
	}
	if _, ok := env["SPORTSAPI_BASE_URL"]; !ok && srv != nil {
		env["SPORTSAPI_BASE_URL"] = srv.URL
	}
	return &App{
		Stdin:      strings.NewReader(""),
		Env:        func(k string) string { return env[k] },
		ConfigDir:  t.TempDir(),
		Keyring:    kr,
		HTTPClient: http.DefaultClient,
	}, kr
}

func (a *App) exec(args ...string) run {
	var out, errb bytes.Buffer
	a.Stdout, a.Stderr = &out, &errb
	a.flags = globalFlags{}
	code := a.Run(context.Background(), args)
	return run{code, out.String(), errb.String()}
}

func server(t *testing.T, h http.HandlerFunc) *httptest.Server {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestCommandTree(t *testing.T) {
	a, _ := testApp(t, nil, nil)
	root := a.rootCommand()
	for _, op := range sportsapi.Operations {
		cmd, _, err := root.Find([]string{kebab(op.Tag), kebab(op.Action)})
		if err != nil || cmd.Name() != kebab(op.Action) {
			t.Errorf("%s: no command", op.ID)
		}
	}
	if _, _, err := root.Find([]string{"stream", "ticket"}); err == nil {
		if c, _, _ := root.Find([]string{"stream", "ticket"}); c.Name() == "ticket" {
			t.Error("stream ticket must not be a command")
		}
	}
	if kebab("topPlayers") != "top-players" || kebab("h2hFixtures") != "h2h-fixtures" {
		t.Error("kebab")
	}
}

func TestCallAndOutputs(t *testing.T) {
	var lastURL string
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		lastURL = r.URL.String()
		if r.Header.Get("Authorization") != "Bearer sk_env" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, `{"data":[{"id":1,"name":"Arsenal","home":{"name":"A"},"points":3.5},{"id":2,"name":"Chelsea","home":{"name":"B"},"points":1}],"meta":{"count":2}}`)
	})
	a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "sk_env"})

	r := a.exec("leagues", "standings", "17", "--season", "61627", "--type", "home")
	if r.code != 0 || lastURL != "/v2/leagues/17/standings?season=61627&type=home" || !strings.Contains(r.stdout, `"count":2`) {
		t.Fatalf("%+v %s", r, lastURL)
	}
	r = a.exec("leagues", "standings", "17", "--season", "1", "-o", "csv")
	if r.stdout != "id,name,home.name,points\n1,Arsenal,A,3.5\n2,Chelsea,B,1\n" {
		t.Errorf("csv:\n%s", r.stdout)
	}
	r = a.exec("leagues", "standings", "17", "--season", "1", "-o", "table", "--fields", "name,home.name")
	if !strings.HasPrefix(r.stdout, "NAME") || !strings.Contains(r.stdout, "Chelsea  B") {
		t.Errorf("table:\n%s", r.stdout)
	}
	r = a.exec("leagues", "standings", "17", "--season", "1", "-o", "jsonl", "--fields", "id")
	if r.stdout != "{\"id\":1}\n{\"id\":2}\n" {
		t.Errorf("jsonl:\n%s", r.stdout)
	}
	r = a.exec("search", "query", "messi")
	if r.code != 0 || lastURL != "/v2/search?q=messi" {
		t.Errorf("search: %+v %s", r, lastURL)
	}
}

func TestUsageErrors(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) { t.Error("no call expected") })
	a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "k"})
	if r := a.exec("leagues", "standings", "17"); r.code != exitUsage || !strings.Contains(r.stderr, "--season is required") {
		t.Errorf("%+v", r)
	}
	if r := a.exec("leagues", "standings", "17", "--season", "1", "--type", "bogus"); r.code != exitUsage {
		t.Errorf("%+v", r)
	}
	if r := a.exec("fixtures", "get", "1", "-o", "xml"); r.code != exitUsage {
		t.Errorf("%+v", r)
	}
	b, _ := testApp(t, srv, nil)
	if r := b.exec("fixtures", "get", "1"); r.code != exitAuth {
		t.Errorf("no key: %+v", r)
	}
}

func TestAPIErrorExitCodes(t *testing.T) {
	for status, code := range map[int]int{400: exitUsage, 401: exitAuth, 402: exitPayment, 403: exitForbidden, 404: exitNotFound, 410: exitGeneric, 429: exitUnavailable, 500: exitServer} {
		srv := server(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"code":"x","message":"nope"}}`)
		})
		a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "k"})
		r := a.exec("fixtures", "get", "1")
		if r.code != code || !strings.Contains(r.stderr, "nope") {
			t.Errorf("%d: %+v", status, r)
		}
	}
}

func TestAllPages(t *testing.T) {
	calls := 0
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		p := r.URL.Query().Get("page")
		if p == "" {
			p = "0"
		}
		next := "true"
		if p == "2" {
			next = "false"
		}
		_, _ = io.WriteString(w, `{"data":[{"id":`+p+`}],"meta":{"page":`+p+`,"hasNextPage":`+next+`}}`)
	})
	a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "k"})
	r := a.exec("teams", "fixtures", "42", "--all", "-o", "jsonl")
	if r.code != 0 || r.stdout != "{\"id\":0}\n{\"id\":1}\n{\"id\":2}\n" || calls != 3 {
		t.Errorf("%+v (%d calls)", r, calls)
	}
	calls = 0
	r = a.exec("teams", "fixtures", "42", "--all", "--max-pages", "2", "-o", "jsonl")
	if calls != 2 || strings.Count(r.stdout, "\n") != 2 {
		t.Errorf("max-pages: %+v", r)
	}
}

// A list the API cuts at its last page is not the whole list: --all says so on stderr (2026-12-24).
func TestAllSaysTruncated(t *testing.T) {
	end := `"truncated":true,"hint":"This is the last page served."`
	srv := server(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":1}],"meta":{"page":50,"hasNextPage":false,`+end+`}}`)
	})
	a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "k"})
	r := a.exec("teams", "fixtures", "42", "--all", "--page", "50", "-o", "jsonl")
	if r.code != 0 || r.stdout != "{\"id\":1}\n" || !strings.Contains(r.stderr, "This is the last page served.") {
		t.Errorf("%+v", r)
	}
	end = `"count":1`
	if r = a.exec("teams", "fixtures", "42", "--all", "-o", "jsonl"); r.stderr != "" {
		t.Errorf("a whole list warns: %+v", r)
	}
}

// The API takes page alone only with a sport: every sport's day is walked by meta.nextCursor (2026-12-24).
func TestAllFollowsNextCursor(t *testing.T) {
	var queries []string
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		queries = append(queries, "page="+q.Get("page")+" cursor="+q.Get("cursor"))
		switch {
		case q.Get("page") != "" && q.Get("page") != "0", q.Get("page") != "" && q.Get("cursor") != "":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"bad_request","message":"page needs sport"}}`)
		case q.Get("cursor") == "":
			_, _ = io.WriteString(w, `{"data":[{"id":1}],"meta":{"page":0,"hasNextPage":true,"nextCursor":"c1"}}`)
		case q.Get("cursor") == "c1":
			_, _ = io.WriteString(w, `{"data":[{"id":2}],"meta":{"page":1,"hasNextPage":true,"nextCursor":"c2"}}`)
		default:
			_, _ = io.WriteString(w, `{"data":[{"id":3}],"meta":{"page":2,"hasNextPage":false,"nextCursor":null}}`)
		}
	})
	a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "k"})
	for _, action := range []string{"list", "summary"} {
		for _, start := range [][]string{nil, {"--page", "0"}} {
			queries = nil
			r := a.exec(append([]string{"fixtures", action, "2026-12-24", "--all", "-o", "jsonl"}, start...)...)
			if r.code != 0 || r.stdout != "{\"id\":1}\n{\"id\":2}\n{\"id\":3}\n" || len(queries) != 3 || queries[2] != "page= cursor=c2" {
				t.Errorf("%s %v: %+v %v", action, start, r, queries)
			}
		}
	}
}

// The help of an ended product says so, in the list of commands and in each command's own line.
func TestHelpNamesAnEndedProduct(t *testing.T) {
	const ended = " (ended 27 December 2026)"
	a := &App{}
	for _, tag := range a.operationCommands() {
		want := tag.Use == "premium"
		for _, c := range append(tag.Commands(), tag) {
			if strings.HasSuffix(c.Short, ended) != want {
				t.Errorf("%s: %q", c.CommandPath(), c.Short)
			}
		}
	}
}

// --all from --page N goes on with N+1 also when the answer names no page.
func TestAllFromAPage(t *testing.T) {
	var pages []string
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Query().Get("page"))
		next := "true"
		if len(pages) == 2 {
			next = "false"
		}
		_, _ = io.WriteString(w, `{"data":[],"meta":{"hasNextPage":`+next+`}}`)
	})
	a, _ := testApp(t, srv, map[string]string{"SPORTSAPI_API_KEY": "k"})
	if r := a.exec("teams", "fixtures", "42", "--all", "--page", "3"); r.code != 0 || strings.Join(pages, ",") != "3,4" {
		t.Errorf("%+v pages %v", r, pages)
	}
}

func TestLoginLogout(t *testing.T) {
	srv := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk_good" {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"bad key"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[]}`)
	})
	a, kr := testApp(t, srv, nil)
	a.Stdin = strings.NewReader("sk_bad\n")
	if r := a.exec("login"); r.code != exitAuth {
		t.Errorf("bad key: %+v", r)
	}
	a.Stdin = strings.NewReader("sk_good\n")
	if r := a.exec("login"); r.code != 0 || kr.m["sportsapi/api-key"] != "sk_good" {
		t.Fatalf("%+v %v", r, kr.m)
	}
	if k, src := a.apiKey(); k != "sk_good" || src != "OS keychain" {
		t.Errorf("%s from %s", k, src)
	}
	if r := a.exec("config", "show"); strings.Contains(r.stdout, "sk_good") {
		t.Error("config show must never print the key")
	}
	a.Stdin = strings.NewReader("sk_good\n")
	if r := a.exec("login", "--no-keychain"); r.code != 0 {
		t.Fatal(r)
	}
	if _, ok := kr.m["sportsapi/api-key"]; ok {
		t.Error("one copy only: the keychain entry must go")
	}
	info, err := os.Stat(filepath.Join(a.ConfigDir, "config.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("config file %v %v", info, err)
	}
	if k, src := a.apiKey(); k != "sk_good" || src != "config file" {
		t.Errorf("%s from %s", k, src)
	}
	if r := a.exec("logout"); r.code != 0 {
		t.Fatal(r)
	}
	if k, _ := a.apiKey(); k != "" {
		t.Error("logout must forget the key")
	}
	// keychain unavailable → the config file
	kr.fail = true
	a.Stdin = strings.NewReader("sk_good\n")
	if r := a.exec("login"); r.code != 0 || !strings.Contains(r.stderr, "config.json") {
		t.Errorf("%+v", r)
	}
}

func TestKeyPrecedence(t *testing.T) {
	a, kr := testApp(t, nil, map[string]string{"SPORTSAPI_API_KEY": "env"})
	kr.m["sportsapi/api-key"] = "chain"
	a.flags.apiKey = "flag"
	if k, _ := a.apiKey(); k != "flag" {
		t.Error(k)
	}
	a.flags.apiKey = ""
	if k, _ := a.apiKey(); k != "env" {
		t.Error(k)
	}
}
