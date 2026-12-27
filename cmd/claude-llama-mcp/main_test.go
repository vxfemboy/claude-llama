package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"claude-llama/internal/config"
	"claude-llama/internal/files"
)

func TestLazyChunkBudget(t *testing.T) {
	dir := t.TempDir()
	guard, err := files.NewGuard(dir)
	if err != nil {
		t.Fatal(err)
	}
	// 6000 bytes fit the default and explicit budgets, but require two
	// chunks plus a reduce call when the model has a 2048-token context.
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 6000)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	config.ResetEnvFileCache()
	t.Cleanup(config.ResetEnvFileCache)
	for _, tc := range []struct {
		name, explicit           string
		wantProbes, callsPerFile int32
	}{
		{"automatic", "", 1, 3},
		{"explicit", "2048", 0, 1},
		{"unavailable", "", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LLAMA_MAX_INPUT_TOKENS", tc.explicit)
			var probes, completions atomic.Int32
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			resume := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/props":
					probes.Add(1)
					if tc.name == "unavailable" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					// The first caller leaves before the shared probe finishes.
					cancel()
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
					_, _ = w.Write([]byte(`{"n_ctx":2048}`))
				case "/v1/chat/completions":
					completions.Add(1)
					_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			cfg := config.Config{APIURL: srv.URL, MaxInputTokens: 6000, Timeout: 3 * time.Second}
			if tc.explicit != "" {
				cfg.MaxInputTokens = 2048
			}
			svc := newService(t.Context(), cfg, guard)
			if _, _, err := svc.Ask(t.Context(), "hello", nil); err != nil {
				t.Fatal(err)
			}
			if _, _, err := svc.Summarize(t.Context(), nil, ""); err == nil || err.Error() != "no content found in given paths" {
				t.Fatalf("empty input returned %v", err)
			}
			paths := []string{path}
			if tc.name == "automatic" {
				stopped, stop := context.WithCancel(t.Context())
				stop()
				if _, _, err := svc.Summarize(stopped, paths, ""); !errors.Is(err, context.Canceled) {
					t.Fatalf("pre-cancelled caller returned %v", err)
				}
			}
			if probes.Load() != 0 {
				t.Fatal("probed before reading a file")
			}
			if tc.name == "automatic" {
				_, _, err := svc.Summarize(ctx, paths, "")
				close(resume)
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled caller returned %v", err)
				}
			}
			var wg sync.WaitGroup
			const n = 4
			for range n {
				wg.Go(func() {
					if _, _, err := svc.Summarize(t.Context(), paths, ""); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			if got := probes.Load(); got != tc.wantProbes {
				t.Errorf("got %d probes, want %d", got, tc.wantProbes)
			}
			if got, want := completions.Load(), 1+n*tc.callsPerFile; got != want {
				t.Errorf("got %d completions, want %d", got, want)
			}
		})
	}
}
