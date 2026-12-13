package relay

import (
	"os"
	"testing"
)

// The tests' relay: a build has one by its sealed address only.
func TestMain(m *testing.M) {
	os.Setenv("SAY_RELAY", "[200:1::1]:7700")
	os.Exit(m.Run())
}
