package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestEmbedPrefix(t *testing.T) {
	long := strings.Repeat("я", 8001)
	for _, tc := range []struct {
		inputs       []string
		timeoutAbove int
		want         []int
	}{
		{[]string{strings.Repeat("я", 4000), strings.Repeat("б", 4000), "в"}, 4, []int{2}},
		{[]string{long, "б"}, 4, []int{1}},
		{[]string{"а", "б", "в", "г"}, 1, []int{4, 2, 1}},
		{[]string{"а"}, 0, []int{1}},
	} {
		var calls []int
		c := *embedClient
		c.Transport = archiveTransport(func(r *http.Request) (*http.Response, error) {
			var req struct{ Input []string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			n := len(req.Input)
			calls = append(calls, n)
			if !slices.Equal(req.Input, tc.inputs[:n]) {
				t.Fatal("changed article text")
			}
			if n > tc.timeoutAbove {
				return nil, context.DeadlineExceeded
			}
			w := httptest.NewRecorder()
			vectors := make([][]float32, n)
			for i := range vectors {
				vectors[i] = make([]float32, embedDims)
			}
			json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors})
			return w.Result(), nil
		})
		got, err := embedPrefix(t.Context(), &c, Config{OllamaURL: "http://ollama", EmbedModel: "test-model"}, tc.inputs)
		if !slices.Equal(calls, tc.want) {
			t.Fatal(calls)
		}
		if tc.timeoutAbove == 0 {
			if err == nil || !strings.Contains(err.Error(), "test-model") {
				t.Fatal(err)
			}
		} else if err != nil || len(got) != calls[len(calls)-1] {
			t.Fatal(len(got), err)
		}
	}
}
