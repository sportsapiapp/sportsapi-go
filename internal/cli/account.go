package cli

import (
	"bufio"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

func (a *App) loginCommand() *cobra.Command {
	var noKeychain bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Save your API key (checked with a call first)",
		Long: `Save your API key: in the OS keychain, or in ~/.config/sportsapi/config.json (0600) with
--no-keychain or when no keychain is available. The key is read from the terminal without
echo, or from stdin (echo $KEY | sportsapi login). It is checked with GET /v2/sports before it
is saved, and only one copy is kept.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			key, err := a.readKey()
			if err != nil {
				return err
			}
			if _, err := a.clientWithKey(key).Sports.List(cmd.Context()); err != nil {
				return fmt.Errorf("the key was not accepted: %w", err)
			}
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			where := "the OS keychain"
			if noKeychain || a.Keyring.Set(keyringService, keyringUser, key) != nil {
				cfg.APIKey = key
				where = a.configPath()
				_ = a.Keyring.Delete(keyringService, keyringUser)
			} else {
				cfg.APIKey = ""
			}
			if err := a.saveConfig(cfg); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(a.Stderr, "Logged in: the key is saved in %s.\n", where)
			return nil
		},
	}
	cmd.Flags().BoolVar(&noKeychain, "no-keychain", false, "keep the key in the config file instead of the OS keychain")
	return cmd
}

func (a *App) readKey() (string, error) {
	var key string
	if a.StdinTTY && a.ReadSecret != nil {
		_, _ = fmt.Fprint(a.Stderr, "API key: ")
		k, err := a.ReadSecret()
		_, _ = fmt.Fprintln(a.Stderr)
		if err != nil {
			return "", err
		}
		key = k
	} else {
		line, err := bufio.NewReader(a.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", usageErrorf("no key on stdin")
		}
		key = line
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", usageErrorf("empty key")
	}
	return key, nil
}

func (a *App) logoutCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Forget the saved API key (keychain and config file)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			_ = a.Keyring.Delete(keyringService, keyringUser)
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			if cfg.APIKey != "" {
				cfg.APIKey = ""
				if err := a.saveConfig(cfg); err != nil {
					return err
				}
			}
			_, _ = fmt.Fprintln(a.Stderr, "Logged out.")
			return nil
		},
	}
}

func (a *App) configCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Show or change the config file (base URL)"}
	cmd.AddCommand(&cobra.Command{
		Use:   "set base-url <url>",
		Short: "Point every call at another server (empty: the default)",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			if args[0] != "base-url" {
				return usageErrorf("unknown setting %q (only base-url)", args[0])
			}
			cfg, err := a.loadConfig()
			if err != nil {
				return err
			}
			cfg.BaseURL = strings.TrimRight(args[1], "/")
			return a.saveConfig(cfg)
		},
	}, &cobra.Command{
		Use:   "show",
		Short: "Print where the key and the base URL come from (never the key)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			_, source := a.apiKey()
			if source == "" {
				source = "none"
			}
			base := a.baseURL()
			if base == "" {
				base = "default"
			}
			_, _ = fmt.Fprintf(a.Stdout, "api key: %s\nbase url: %s\nconfig file: %s\n", source, base, a.configPath())
			return nil
		},
	})
	return cmd
}
