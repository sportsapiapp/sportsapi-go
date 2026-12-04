package cli

import "os"

// getenv is the CLI's one environment read (SPORTSAPI_API_KEY, SPORTSAPI_BASE_URL).
func getenv(name string) string { return os.Getenv(name) }
