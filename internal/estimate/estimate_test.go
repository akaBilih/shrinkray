package estimate

import (
	"testing"
	"time"

	"github.com/gwlsn/shrinkray/internal/ffmpeg"
)

func TestOutput(t *testing.T) {
	// A 90 minute 4K HEVC remux at about 70 Mb/s with a lossless track.
	remux := &ffmpeg.ProbeResult{
		Size: 48_000_000_000, Duration: 90 * time.Minute, Width: 3840, Height: 2160,
		FrameRate: 23.976, IsHEVC: true,
		Streams: []ffmpeg.ProbeStream{{Index: 1, Type: "audio", Codec: "truehd"}},
	}
	keep4k := Output(remux, &ffmpeg.Preset{Codec: ffmpeg.CodecHEVC}, nil)
	to1080 := Output(remux, &ffmpeg.Preset{Codec: ffmpeg.CodecHEVC, MaxHeight: 1080}, nil)
	noAudio := Output(remux, &ffmpeg.Preset{Codec: ffmpeg.CodecHEVC, MaxHeight: 1080}, []int{1})
	if !(noAudio < to1080 && to1080 < keep4k && keep4k < remux.Size) {
		t.Errorf("4k %d, 1080p %d, without audio %d", keep4k, to1080, noAudio)
	}

	// A file already smaller than the target cannot gain from the same codec much.
	small := &ffmpeg.ProbeResult{
		Size: 700_000_000, Duration: 90 * time.Minute, Width: 1920, Height: 1080, IsAV1: true,
	}
	if got := Output(small, &ffmpeg.Preset{Codec: ffmpeg.CodecHEVC}, nil); got < small.Size*9/10 {
		t.Errorf("low bitrate AV1 predicted to shrink to %d", got)
	}
	if Output(&ffmpeg.ProbeResult{}, &ffmpeg.Preset{}, nil) != 0 {
		t.Error("unknown file should give no estimate")
	}
}
