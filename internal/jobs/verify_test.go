package jobs

import (
	"testing"
	"time"

	"github.com/gwlsn/shrinkray/internal/ffmpeg"
)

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
		err := checkOutput(&ffmpeg.ProbeResult{VideoCodec: c.codec, Duration: c.got}, c.want)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}
