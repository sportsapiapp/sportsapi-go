package sportsapi

import (
	"os"
	"testing"

	"github.com/sportsapiapp/sportsapi-go/v2/internal/testnet"
)

func TestMain(m *testing.M) { os.Exit(testnet.Main(m)) }
