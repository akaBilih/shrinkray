package monitor

import (
	"testing"
	"time"
)

func TestParseCPU(t *testing.T) {
	busy, total, ok := parseCPU("cpu  100 0 50 800 50 0 0 0 30 0\ncpu0 1 2 3 4\n")
	if !ok || busy != 150 || total != 1000 {
		t.Fatalf("busy %d total %d ok %v", busy, total, ok)
	}
}

func TestBusiestEngine(t *testing.T) {
	read := func(text string) map[string]engineSample {
		client, sample, ok := parseFdinfo(text)
		if !ok {
			t.Fatal("not parsed")
		}
		return map[string]engineSample{client: sample}
	}

	i915 := "drm-driver:\ti915\ndrm-client-id:\t7\ndrm-engine-capacity-video:\t2\n"
	got := busiestEngine(
		read(i915+"drm-engine-video:\t1000000000 ns\ndrm-engine-render:\t0 ns\n"),
		read(i915+"drm-engine-video:\t2000000000 ns\ndrm-engine-render:\t100000000 ns\n"),
		time.Second)
	if got != 50 {
		t.Errorf("i915: got %v, want 50", got)
	}

	xe := "drm-driver:\txe\ndrm-client-id:\t9\n"
	got = busiestEngine(
		read(xe+"drm-cycles-vcs:\t100\ndrm-total-cycles-vcs:\t1000\n"),
		read(xe+"drm-cycles-vcs:\t400\ndrm-total-cycles-vcs:\t2000\n"),
		time.Second)
	if got != 30 {
		t.Errorf("xe: got %v, want 30", got)
	}

	if _, _, ok := parseFdinfo("pos:\t0\nflags:\t02\n"); ok {
		t.Error("ordinary file taken for a DRM one")
	}
}
