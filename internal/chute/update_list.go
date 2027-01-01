package chute

import (
	"encoding/json"
	"os"
)

// Kept separate so a test build can fail this write before the rename.
func writeUpdateList(f *os.File, h handoff) error {
	return json.NewEncoder(f).Encode(h)
}
