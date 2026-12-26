package main

import (
	"math"
	"testing"
)

func TestRidgeRecoversLine(t *testing.T) {
	var X [][]float64
	var y []float64
	for i := range 20 {
		x := float64(i)
		X = append(X, []float64{1, x, x * x})
		y = append(y, 1+2*x-0.1*x*x)
	}
	w := ridge(X, y, 1e-9)
	for i, want := range []float64{1, 2, -0.1} {
		if math.Abs(w[i]-want) > 1e-4 {
			t.Fatalf("w[%d] = %v, want %v", i, w[i], want)
		}
	}
}

func TestPCA2FollowsMainAxis(t *testing.T) {
	var X [][]float64
	for i := range 10 {
		x := float64(i)
		X = append(X, []float64{x, 2 * x, 0.05 * float64(i%2)})
	}
	p := pca2(X)
	dir := p[1][0] - p[0][0]
	for i := 1; i < len(p); i++ {
		if (p[i][0]-p[i-1][0])*dir <= 0 {
			t.Fatalf("first axis is not monotonic along the line: %v", p)
		}
	}
	if lo, hi := min(p[0][0], p[9][0]), max(p[0][0], p[9][0]); lo != 0 || math.Abs(hi-1) > 1e-9 {
		t.Fatalf("first axis not scaled to [0, 1]: %v", p)
	}
}

func TestStripHTML(t *testing.T) {
	got := stripHTML(`<p>Hi&amp;<b>bye</b></p><script>alert(1)</script>`)
	if got != "Hi& bye" {
		t.Fatalf("got %q", got)
	}
}
