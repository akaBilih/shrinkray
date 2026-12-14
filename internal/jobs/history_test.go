package jobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gwlsn/shrinkray/internal/ffmpeg"
)

func TestClearHistoryKeepsMarksAndSticks(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "queue.json")
	converted, marked := filepath.Join(dir, "converted.mkv"), filepath.Join(dir, "marked.mkv")
	for _, p := range []string{converted, marked} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	q, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	job, err := q.Add(converted, "compress-hevc", &ffmpeg.ProbeResult{Path: converted, Size: 100, Duration: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.StartJob(job.ID, filepath.Join(dir, "tmp"), ""); err != nil {
		t.Fatal(err)
	}
	if err := q.CompleteJob(job.ID, converted, 50); err != nil {
		t.Fatal(err)
	}
	q.MarkProcessedPaths([]string{marked})
	q.ClearProcessedHistory()

	// The finished job is still queued, which used to bring the history back.
	again, err := NewQueue(file)
	if err != nil {
		t.Fatal(err)
	}
	paths := again.ProcessedPaths()
	if _, ok := paths[marked]; !ok || len(paths) != 1 {
		t.Fatalf("after clear and restart: %v", paths)
	}
	if again.ClearMarkedPaths() != 1 || len(again.ProcessedPaths()) != 0 {
		t.Error("manual marks not removed")
	}
}
