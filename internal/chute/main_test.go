package chute

import (
	"os"
	"slices"
	"testing"
)

// A program with paired hosts starts itself again as "link NAME" and "watch NAME". In a test
// that program is this test binary, which would run all tests, and start the next one, until
// go test deletes the file.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && slices.Contains([]string{"link", "watch", "handle"}, os.Args[1]) {
		return
	}
	os.Exit(m.Run())
}
