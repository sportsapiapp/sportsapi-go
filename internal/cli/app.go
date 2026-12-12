// Package cli is the sportsapi command: one subcommand per API operation, built at start-up
// from the SDK's Operations table, plus login, logout, config and watch.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	sportsapi "github.com/sportsapiapp/sportsapi-go/v2"
)

// version is set at release time (-ldflags "-X …/internal/cli.version=1.2.3"); a binary built by
// `go install …@vX.Y.Z` has none, so cliVersion reads the module version Go recorded instead.
var version = "dev"

// cliVersion is the version the command reports: the release's, else the installed module's, else "dev".
func cliVersion() string {
	return versionFrom(version, debug.ReadBuildInfo)
}

// versionFrom picks the reported version (split out so a test can pass its own build info).
func versionFrom(linked string, read func() (*debug.BuildInfo, bool)) string {
	if linked != "dev" {
		return linked
	}
	if info, ok := read(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return strings.TrimPrefix(v, "v")
		}
	}
	return linked
}

// App holds the command's environment; tests replace any part of it.
type App struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Env reads an environment variable (SPORTSAPI_API_KEY, SPORTSAPI_BASE_URL).
	Env func(string) string
	// ConfigDir holds config.json.
	ConfigDir  string
	Keyring    Keyring
	HTTPClient *http.Client
	// StdoutTTY and StdinTTY say whether the streams are terminals (pretty JSON, the key prompt).
	StdoutTTY, StdinTTY bool
	// ReadSecret reads a line without echo from a terminal.
	ReadSecret func() (string, error)

	flags globalFlags
}

type globalFlags struct {
	apiKey     string
	baseURL    string
	output     string
	fields     string
	raw        bool
	timeout    time.Duration
	maxRetries int
}

// NewApp returns the App of the real process.
func NewApp() *App {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	dir := filepath.Join(home, ".config", "sportsapi")
	if xdg := getenv("XDG_CONFIG_HOME"); xdg != "" {
		dir = filepath.Join(xdg, "sportsapi")
	}
	return &App{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		Env:        getenv,
		ConfigDir:  dir,
		Keyring:    osKeyring{},
		HTTPClient: http.DefaultClient,
		StdoutTTY:  term.IsTerminal(int(os.Stdout.Fd())),
		StdinTTY:   term.IsTerminal(int(os.Stdin.Fd())),
		ReadSecret: func() (string, error) {
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			return string(b), err
		},
	}
}

// Run executes the command line and returns the process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	root := a.rootCommand()
	root.SetArgs(args)
	root.SetOut(a.Stdout)
	root.SetErr(a.Stderr)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return exitOK
	}
	if errors.Is(err, context.Canceled) {
		return exitOK
	}
	_, _ = fmt.Fprintln(a.Stderr, "sportsapi:", errorText(err))
	return exitCode(err)
}

func (a *App) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:   "sportsapi",
		Short: "The SportsAPI command line: every REST operation, and the live WebSocket stream",
		Long: `The SportsAPI command line (https://sportsapi.app/docs).

  sportsapi login                                   save your API key
  sportsapi livescores list --sport football        any operation: sportsapi <tag> <action>
  sportsapi fixtures lineups 201331 -o table
  sportsapi teams fixtures 3758 --type recent --all every page
  sportsapi watch livescores --state                the WebSocket stream (Business, Enterprise)

The key: --api-key, else SPORTSAPI_API_KEY, else the OS keychain, else the config file.
The base URL: --base-url, else SPORTSAPI_BASE_URL, else the config file, else ` + sportsapi.DefaultBaseURL + `.

` + exitCodesHelp,
		Version:       cliVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	pf := root.PersistentFlags()
	pf.StringVar(&a.flags.apiKey, "api-key", "", "API key (default: SPORTSAPI_API_KEY, the keychain, the config file)")
	pf.StringVar(&a.flags.baseURL, "base-url", "", "API base URL")
	pf.StringVarP(&a.flags.output, "output", "o", "json", "output: json, jsonl, table or csv")
	pf.StringVar(&a.flags.fields, "fields", "", "comma-separated fields to keep (dotted paths: home.name)")
	pf.BoolVar(&a.flags.raw, "raw", false, "print the answer's body as received")
	pf.DurationVar(&a.flags.timeout, "timeout", 30*time.Second, "timeout per attempt")
	pf.IntVar(&a.flags.maxRetries, "max-retries", 2, "retries after a 429 rate_limited, a 503 or a network error")

	for _, tag := range a.operationCommands() {
		root.AddCommand(tag)
	}
	root.AddCommand(a.loginCommand(), a.logoutCommand(), a.configCommand(), a.watchCommand())
	return root
}

// client builds the SDK client from the resolved key and base URL.
func (a *App) client() (*sportsapi.Client, error) {
	key, _ := a.apiKey()
	if key == "" {
		return nil, &exitError{code: exitAuth, err: errors.New("no API key: run `sportsapi login`, set SPORTSAPI_API_KEY or pass --api-key")}
	}
	return a.clientWithKey(key), nil
}

func (a *App) clientWithKey(key string) *sportsapi.Client {
	opts := []sportsapi.Option{
		sportsapi.WithAPIKey(key),
		sportsapi.WithHTTPClient(a.HTTPClient),
		sportsapi.WithTimeout(a.flags.timeout),
		sportsapi.WithMaxRetries(a.flags.maxRetries),
		sportsapi.WithUserAgent("sportsapi-cli/" + version),
	}
	if u := a.baseURL(); u != "" {
		opts = append(opts, sportsapi.WithBaseURL(u))
	}
	return sportsapi.NewClient(opts...)
}
