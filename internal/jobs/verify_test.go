package jobs

import (
	"testing"
	"time"

	"github.com/gwlsn/shrinkray/internal/ffmpeg"
)

func TestCheckSkipReasonDownscale(t *testing.T) {
	downscale := &ffmpeg.Preset{Codec: ffmpeg.CodecHEVC, MaxHeight: 1080}
	if got := checkSkipReason(&ffmpeg.ProbeResult{IsHEVC: true, Height: 1600}, downscale); got != "" {
		t.Errorf("HEVC above the target height skipped: %s", got)
	}
	if got := checkSkipReason(&ffmpeg.ProbeResult{IsHEVC: true, Height: 800}, downscale); got == "" {
		t.Error("file already small enough was not skipped")
	}
	if got := checkSkipReason(&ffmpeg.ProbeResult{IsHEVC: true, Width: 2560, Height: 1072}, downscale); got != "" {
		t.Errorf("file wider than the screen skipped: %s", got)
	}
	small := func(hevc bool, size int64) *ffmpeg.ProbeResult {
		return &ffmpeg.ProbeResult{IsHEVC: hevc, Width: 1280, Height: 720, Size: size, Duration: time.Hour, FrameRate: 24}
	}
	if got := checkSkipReason(small(false, 1_000_000_000), downscale); got != "" {
		t.Errorf("small H.264 file skipped: %s", got)
	}
	if got := checkSkipReason(small(true, 8_000_000_000), downscale); got != "" {
		t.Errorf("small but heavy HEVC file skipped: %s", got)
	}
	if got := checkSkipReason(small(true, 500_000_000), downscale); got == "" {
		t.Error("small compact HEVC file was not skipped")
	}
	compress := &ffmpeg.Preset{Codec: ffmpeg.CodecHEVC}
	if got := checkSkipReason(&ffmpeg.ProbeResult{IsHEVC: true, Height: 1600}, compress); got == "" {
		t.Error("same codec without downscaling was not skipped")
	}
}

func TestCheckOutputAudio(t *testing.T) {
	if checkOutput(&ffmpeg.ProbeResult{VideoCodec: "hevc"}, 0, true) == nil {
		t.Error("output that lost all audio was accepted")
	}
}

func TestCheckOutput(t *testing.T) {
	cases := []struct {
		name  string
		codec string
		got   time.Duration
		want  time.Duration
		ok    bool
	}{
		{"same length", "hevc", time.Hour, time.Hour, true},
		{"within 1%", "hevc", time.Hour - 30*time.Second, time.Hour, true},
		{"short clip rounding", "hevc", 6 * time.Second, 5 * time.Second, true},
		{"truncated", "hevc", 40 * time.Minute, time.Hour, false},
		{"no duration", "hevc", 0, time.Hour, false},
		{"no video", "", time.Hour, time.Hour, false},
		{"unknown source length", "hevc", time.Minute, 0, true},
	}
	for _, c := range cases {
		err := checkOutput(&ffmpeg.ProbeResult{VideoCodec: c.codec, Duration: c.got}, c.want, false)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}
