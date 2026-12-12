// Command gen writes the SDK's *_gen.go files from the OpenAPI document (go generate), or with
// -check reports them stale (exit 1).
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sportsapiapp/sportsapi-go/v2/internal/gen"
)

func main() {
	specPath := flag.String("spec", "openapi.json", "the OpenAPI document")
	out := flag.String("out", ".", "the SDK's directory")
	check := flag.Bool("check", false, "report stale files instead of writing them")
	flag.Parse()
	stale, err := gen.Run(*specPath, *out, *check)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(2)
	}
	if *check && len(stale) > 0 {
		fmt.Fprintln(os.Stderr, "stale generated files (run go generate):", stale)
		os.Exit(1)
	}
}
