package jobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDayStats(t *testing.T) {
	file := filepath.Join(t.TempDir(), "queue.json")
	q, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	for _, id := range []string{"a", "b", "c"} {
		q.jobs[id] = &Job{ID: id, InputPath: "/media/" + id, Status: StatusRunning, InputSize: 1000,
			Duration: 60000, VideoCodec: "h264", StartedAt: time.Now().Add(-30 * time.Second)}
		q.order = append(q.order, id)
	}
	q.mu.Unlock()

	if err := q.CompleteJob("a", "/media/a.mkv", 400); err != nil {
		t.Fatal(err)
	}
	// Completing it again must not count it twice.
	if err := q.CompleteJob("a", "/media/a.mkv", 400); err != nil {
		t.Fatal(err)
	}
	if err := q.NoGainJob("b", "larger"); err != nil {
		t.Fatal(err)
	}
	if err := q.FailJob("c", "boom"); err != nil {
		t.Fatal(err)
	}

	check := func(q *Queue) {
		t.Helper()
		days := q.History()
		if len(days) != 1 {
			t.Fatalf("days: %+v", days)
		}
		d := days[0]
		if d.Encoded != 1 || d.NoGain != 1 || d.Failed != 1 || d.Saved != 600 ||
			d.InputBytes != 1000 || d.VideoSecs != 60 || d.SavedByCodec["h264"] != 600 {
			t.Fatalf("day: %+v", d)
		}
	}
	// A hardware failure that is retried with the CPU is not counted.
	hw := &Job{ID: "d", InputPath: "/media/d", PresetID: "compress-hevc", Status: StatusRunning}
	q.mu.Lock()
	q.jobs["d"] = hw
	q.order = append(q.order, "d")
	q.mu.Unlock()
	if q.AddSoftwareFallback(hw, "gpu") == nil {
		t.Fatal("no fallback job")
	}
	if err := q.FailJob("d", "gpu"); err != nil {
		t.Fatal(err)
	}
	check(q)

	// Clearing the job list leaves the statistics alone, also after a restart.
	q.Clear(true)
	check(q)
	time.Sleep(300 * time.Millisecond)
	reloaded, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	check(reloaded)
}

// A queue file from before the statistics starts them from its finished jobs.
func TestDayStatsFromOldQueue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "queue.json")
	old := `{"jobs":[{"id":"a","status":"complete","input_size":1000,"space_saved":600,"completed_at":"2026-12-01T12:00:00Z"},
		{"id":"b","status":"pending"}],"order":["a","b"]}`
	if err := os.WriteFile(file, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	q, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	if days := q.History(); len(days) != 1 || days[0].Encoded != 1 || days[0].Saved != 600 {
		t.Fatalf("days: %+v", days)
	}
}
