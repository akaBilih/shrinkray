package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gwlsn/shrinkray/internal/browse"
	"github.com/gwlsn/shrinkray/internal/config"
	"github.com/gwlsn/shrinkray/internal/ffmpeg"
	"github.com/gwlsn/shrinkray/internal/jobs"
)

func TestNotifyIfIdle(t *testing.T) {
	var messages []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		messages = append(messages, string(body))
	}))
	defer server.Close()

	cfg := config.DefaultConfig()
	cfg.NtfyServer, cfg.NtfyTopic, cfg.NotifyOnComplete = server.URL, "topic", true
	queue, _ := jobs.NewQueue("")
	h := NewHandler(browse.NewBrowser(ffmpeg.NewProber("ffprobe"), t.TempDir()), queue, nil, cfg, "")

	probe := &ffmpeg.ProbeResult{Size: 1000}
	first, _ := queue.Add("/media/a.mkv", "compress", probe)
	second, _ := queue.Add("/media/b.mkv", "compress", probe)

	queue.StartJob(first.ID, "/tmp/a", "cpu")
	queue.CompleteJob(first.ID, "/media/a.mkv", 400)
	h.notifyIfIdle()
	if len(messages) != 0 {
		t.Fatalf("notified with work pending: %v", messages)
	}

	queue.StartJob(second.ID, "/tmp/b", "cpu")
	queue.FailJob(second.ID, "boom")
	h.notifyIfIdle()
	h.notifyIfIdle()
	if len(messages) != 1 || !strings.Contains(messages[0], "b.mkv") {
		t.Fatalf("expected one message naming the failure, got %v", messages)
	}
	if !cfg.NotifyOnComplete {
		t.Error("notifications must stay enabled after sending")
	}

	cfg.NotifyOnlyFailures = true
	third, _ := queue.Add("/media/c.mkv", "compress", probe)
	queue.StartJob(third.ID, "/tmp/c", "cpu")
	queue.CompleteJob(third.ID, "/media/c.mkv", 400)
	h.notifyIfIdle()
	if len(messages) != 1 {
		t.Errorf("notified a success in failures-only mode: %v", messages)
	}
}
