package api

import (
	"testing"
	"time"
)

func TestFinishTime(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }
	const h = 3600.0
	night := window{enabled: true, start: 22, end: 6}
	cases := []struct {
		name          string
		busy, waiting []float64
		workers       int
		schedule      window
		want          time.Time
	}{
		{"one worker", []float64{h}, []float64{2 * h, 3 * h}, 1, window{}, at(14, 18)},
		{"two workers", []float64{h}, []float64{2 * h, 3 * h}, 2, window{}, at(14, 16)},
		{"into another day", nil, []float64{20 * h}, 1, window{}, at(15, 8)},
		{"waits for tonight", nil, []float64{h}, 1, night, at(14, 23)},
		// Started at 22 it runs past the window; the next one waits a day.
		{"runs past the end", nil, []float64{10 * h, h}, 1, night, at(15, 23)},
		{"running job ignores the window", []float64{2 * h}, nil, 1, night, at(14, 14)},
		{"window ignored", nil, []float64{5 * h, 5 * h}, 1, window{enabled: true, start: 22, end: 6, ignored: true}, at(14, 22)},
		// The second job would start after the date, so it waits for tonight.
		{"ignored until a date", nil, []float64{5 * h, h}, 1, window{enabled: true, start: 22, end: 6, until: at(14, 15)}, at(14, 23)},
		{"several nights", nil, []float64{5 * h, 5 * h, 5 * h}, 1, night, at(16, 3)},
		{"day window already passed", nil, []float64{h}, 1, window{enabled: true, start: 8, end: 10}, at(15, 9)},
	}
	for _, c := range cases {
		got, ok := finishTime(now, c.busy, c.waiting, c.workers, c.schedule)
		if !ok || !got.Equal(c.want) {
			t.Errorf("%s: got %v %v, want %v", c.name, got, ok, c.want)
		}
	}
	if _, ok := finishTime(now, nil, []float64{h}, 1, window{enabled: true, start: 5, end: 5}); ok {
		t.Error("an empty window should never finish")
	}
}
