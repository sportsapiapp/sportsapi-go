package sportsapi

import "os"

// The one environment read of the SDK: SPORTSAPI_API_KEY and SPORTSAPI_BASE_URL, the usual SDK
// convention for values the caller did not pass (a deliberate exception to the project's no-env
// rule, which is about server configuration).
func apiKeyFromEnv() string  { return os.Getenv("SPORTSAPI_API_KEY") }
func baseURLFromEnv() string { return os.Getenv("SPORTSAPI_BASE_URL") }

// liveStreamFromEnv opts TestLive into the stream (SPORTSAPI_LIVE_STREAM=1).
func liveStreamFromEnv() bool { return os.Getenv("SPORTSAPI_LIVE_STREAM") == "1" }
