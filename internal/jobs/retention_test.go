package jobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRetentionSweep(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }

	store := filepath.Join(dir, "retained.json")
	ledger := newRetentionLedger(store)
	now := time.Now()

	old := write("a.mp4.old", "original")
	ledger.Add(old, write("a.mkv", "new"), now)
	changed := write("b.mp4.old", "original")
	ledger.Add(changed, write("b.mkv", "new"), now)
	write("b.mp4.old", "edited since")
	orphan := write("c.mp4.old", "original")
	ledger.Add(orphan, filepath.Join(dir, "c.mkv"), now) // output missing
	stranger := write("d.mp4.old", "not ours")

	day := 24 * time.Hour
	ledger.Sweep(0, now.Add(100*day))
	ledger.Sweep(7*day, now.Add(6*day))
	if !exists(old) {
		t.Fatal("deleted too early")
	}

	// The ledger survives a restart.
	newRetentionLedger(store).Sweep(7*day, now.Add(8*day))
	if exists(old) {
		t.Error("expired original was not deleted")
	}
	for _, path := range []string{changed, orphan, stranger} {
		if !exists(path) {
			t.Errorf("%s must not be deleted", filepath.Base(path))
		}
	}
}
