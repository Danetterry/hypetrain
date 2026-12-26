package main

import (
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// ridge solves (XᵀX + λI)w = Xᵀy with Gauss-Jordan elimination; feature count is tiny.
func ridge(X [][]float64, y []float64, lambda float64) []float64 {
	n := len(X[0])
	A := make([][]float64, n)
	for i := range A {
		A[i] = make([]float64, n+1)
		if i > 0 {
			A[i][i] = lambda
		}
	}
	for r, x := range X {
		for i := range n {
			for j := range n {
				A[i][j] += x[i] * x[j]
			}
			A[i][n] += x[i] * y[r]
		}
	}
	for c := range n {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(A[r][c]) > math.Abs(A[p][c]) {
				p = r
			}
		}
		A[c], A[p] = A[p], A[c]
		if !finite(A[c][c]) || math.Abs(A[c][c]) < 1e-12 {
			return nil
		}
		for r := range n {
			if r != c {
				f := A[r][c] / A[c][c]
				for k := c; k <= n; k++ {
					A[r][k] -= f * A[c][k]
				}
			}
		}
	}
	w := make([]float64, n)
	for i := range n {
		w[i] = A[i][n] / A[i][i]
		if !finite(w[i]) {
			return nil
		}
	}
	return w
}

// pca2 projects rows onto their top two principal components (power iteration on the centred data), each axis scaled to [0, 1].
func pca2(X [][]float64) [][2]float64 {
	n, d := len(X), len(X[0])
	mean := make([]float64, d)
	for _, x := range X {
		for j, v := range x {
			mean[j] += v / float64(n)
		}
	}
	C := make([][]float64, n)
	for i, x := range X {
		C[i] = make([]float64, d)
		for j, v := range x {
			C[i][j] = v - mean[j]
		}
	}
	out := make([][2]float64, n)
	var comps [][]float64
	for k := range 2 {
		// a fixed start keeps the map's orientation stable between reloads
		v := make([]float64, d)
		for j := range v {
			v[j] = math.Sin(float64(j*(k+1) + 1))
		}
		for range 60 {
			w := make([]float64, d)
			for _, c := range C {
				s := dot(c, v)
				for j := range w {
					w[j] += s * c[j]
				}
			}
			for _, u := range comps {
				s := dot(w, u)
				for j := range w {
					w[j] -= s * u[j]
				}
			}
			norm := math.Sqrt(dot(w, w))
			if norm == 0 {
				break
			}
			for j := range w {
				w[j] /= norm
			}
			v = w
		}
		comps = append(comps, v)
		lo, hi := math.Inf(1), math.Inf(-1)
		for i, c := range C {
			out[i][k] = dot(c, v)
			lo, hi = min(lo, out[i][k]), max(hi, out[i][k])
		}
		for i := range out {
			if hi > lo {
				out[i][k] = (out[i][k] - lo) / (hi - lo)
			} else {
				out[i][k] = 0.5
			}
		}
	}
	return out
}

func dot(a, b []float64) (s float64) {
	for i := range a {
		s += a[i] * b[i]
	}
	return
}

var tagRe = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>|<style[^>]*>.*?</style>|<[^>]+>`)

func stripHTML(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(s, " "))), " ")
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func vecLiteral(v []float32) string {
	parts := make([]string, len(v))
	for i, f := range v {
		parts[i] = strconv.FormatFloat(float64(f), 'f', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
