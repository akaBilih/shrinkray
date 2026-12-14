package api

import "testing"

func TestFinishTime(t *testing.T) {
	cases := []struct {
		busy, waiting []float64
		workers       int
		want          float64
	}{
		{[]float64{10}, []float64{20, 30}, 1, 60},
		{[]float64{10}, []float64{20, 30}, 2, 40},
		{nil, []float64{5}, 0, 5},
		// Lowering the workers leaves more running than allowed.
		{[]float64{10, 20}, []float64{5}, 1, 20},
	}
	for _, c := range cases {
		if got := finishTime(c.busy, c.waiting, c.workers); got != c.want {
			t.Errorf("%v %v on %d: got %v, want %v", c.busy, c.waiting, c.workers, got, c.want)
		}
	}
}
