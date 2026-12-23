package download

import "testing"

// NZBGet deletes a job's folder only when the job failed; after a good one
// the folder stays, so whoever removes the job must clear it.
func TestNZBGetLeavesData(t *testing.T) {
	c, err := New(Config{Kind: "nzbget", Settings: map[string]string{"url": "http://127.0.0.1:1"}})
	if err != nil {
		t.Fatal(err)
	}
	if lv, ok := c.(interface{ LeavesData() bool }); !ok || !lv.LeavesData() {
		t.Error("NZBGet is trusted to delete a finished job's folder, which it does not do")
	}
}
