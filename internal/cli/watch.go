package cli

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/spf13/cobra"

	sportsapi "github.com/sportsapiapp/sportsapi-go/v2"
)

// stateFrames change a channel's state (watch --state prints it after each).
var stateFrames = []string{"snapshot", "fixture", "delta", "race", "raceSessions", "raceResults", "subscribed"}

func (a *App) watchCommand() *cobra.Command {
	var state, pings, noCompression bool
	cmd := &cobra.Command{
		Use:   "watch <channel>...",
		Short: "Follow the WebSocket stream (Business, Enterprise): livescores, sport:{slug}, fixture:{id}, league:{id}, race:{id}",
		Long: `Follow the WebSocket stream until Ctrl-C. Channels: livescores, sport:{slug},
fixture:{id}, league:{id}, race:{id}. Prints every frame as a JSON line (pings left out unless
--pings); with --state, the channel's merged state instead — {"channel", "state"} after each
frame that changes it (a list channel's state is its fixtures, by id). The stream reconnects by
itself and replays what it missed.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client()
			if err != nil {
				return err
			}
			s, err := client.Stream(cmd.Context(), args, &sportsapi.StreamOptions{NoCompression: noCompression})
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			for f := range s.Frames() {
				if !pings && (f.Type == "ping" || f.Type == "pong") {
					continue
				}
				if !state || f.Type == "error" || f.Type == "welcome" || f.Type == "unsubscribed" {
					if !state || f.Type == "error" {
						if err := writeLine(a, f.Raw); err != nil {
							return err
						}
					}
					continue
				}
				if !slices.Contains(stateFrames, f.Type) || f.Channel == "" {
					continue
				}
				b, err := json.Marshal(map[string]any{"channel": f.Channel, "state": s.State(f.Channel)})
				if err != nil {
					return err
				}
				if err := writeLine(a, b); err != nil {
					return err
				}
			}
			if err := s.Err(); err != nil {
				return err
			}
			if cmd.Context().Err() != nil {
				return nil
			}
			return errors.New("stream ended")
		},
	}
	cmd.Flags().BoolVar(&state, "state", false, "print each channel's merged state instead of the frames")
	cmd.Flags().BoolVar(&pings, "pings", false, "print ping frames too")
	cmd.Flags().BoolVar(&noCompression, "no-compression", false, "ask for plain WebSocket frames instead of permessage-deflate")
	return cmd
}

func writeLine(a *App, b []byte) error {
	_, err := a.Stdout.Write(append(append([]byte{}, b...), '\n'))
	return err
}
