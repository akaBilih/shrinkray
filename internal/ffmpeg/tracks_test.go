package ffmpeg

import (
	"slices"
	"testing"
)

func TestExcludedStreams(t *testing.T) {
	streams := []ProbeStream{
		{Index: 0, Type: "video"},
		{Index: 1, Type: "audio", Language: "spa"},
		{Index: 2, Type: "audio", Language: "eng"},
		{Index: 3, Type: "audio"},
		{Index: 4, Type: "subtitle", Language: "spa"},
		{Index: 5, Type: "subtitle", Language: "fre"},
	}
	cases := []struct {
		name    string
		options TrackOptions
		want    []int
	}{
		{"off", TrackOptions{}, nil},
		{"mode without languages", TrackOptions{Audio: TrackFilter{Mode: FilterKeep}}, nil},
		{"keep with two letter code", TrackOptions{Audio: TrackFilter{FilterKeep, "es"}}, []int{2}},
		{"remove", TrackOptions{Subtitles: TrackFilter{FilterRemove, "fra"}}, []int{5}},
		{"keep subtitles may drop all", TrackOptions{Subtitles: TrackFilter{FilterKeep, "jpn"}}, []int{4, 5}},
		{"never drop every audio track", TrackOptions{Audio: TrackFilter{FilterRemove, "spa,eng,und"}}, nil},
	}
	for _, c := range cases {
		if got := ExcludedStreams(streams, c.options); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}

	// An untagged track counts as audio left over, so only the tagged ones go.
	got := ExcludedStreams(streams, TrackOptions{Audio: TrackFilter{FilterKeep, "jpn"}})
	if !slices.Equal(got, []int{1, 2}) {
		t.Errorf("keep unknown language: got %v", got)
	}
}
