package github

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// scripted returns the given statuses in order (the last one repeats) and counts calls.
func scripted(calls *atomic.Int32, statuses []int, headers map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1)) - 1
		st := statuses[min(n, len(statuses)-1)]
		if st != http.StatusOK {
			for k, v := range headers {
				w.Header().Set(k, v)
			}
			writeJSON(w, st, map[string]any{"message": http.StatusText(st)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": 1, "number": 7})
	}
}

func TestRetry_Policy(t *testing.T) {
	soon := strconv.FormatInt(time.Now().Add(-time.Second).Unix(), 10) // reset already passed → ~1s wait capped by test MaxWait
	tests := []struct {
		name      string
		method    string // GET → GetPullRequest metadata, POST → CreateReview
		statuses  []int
		headers   map[string]string
		wantCalls int32
		wantErr   bool
	}{
		{"GET 502 then ok", "GET", []int{502, 503, 200}, nil, 3, false},
		{"GET 500 exhausts retries", "GET", []int{500}, nil, 4, true},
		{"GET 404 not retried", "GET", []int{404}, nil, 1, true},
		{"GET 403 permission not retried", "GET", []int{403}, nil, 1, true},
		{"GET 403 rate limit retried", "GET", []int{403, 200}, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": soon}, 2, false},
		{"POST 502 not retried (may be applied)", "POST", []int{502, 200}, nil, 1, true},
		{"POST 429 retried (rejected)", "POST", []int{429, 200}, map[string]string{"Retry-After": "0"}, 2, false},
		{"POST secondary limit 403 with Retry-After retried", "POST", []int{403, 200}, map[string]string{"Retry-After": "0"}, 2, false},
		{"Retry-After beyond MaxWait not retried", "GET", []int{429, 200}, map[string]string{"Retry-After": "3600"}, 1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeAPI(t)
			var calls atomic.Int32
			h := scripted(&calls, tt.statuses, tt.headers)
			f.mux.HandleFunc("GET /repos/o/r/pulls/7", h)
			f.mux.HandleFunc("GET /repos/o/r/pulls/7/files", paginate(f.URL, []map[string]any{}))
			f.mux.HandleFunc("POST /repos/o/r/pulls/7/reviews", h)

			c := f.client(t, func(o *Options) { o.MaxWait = 2 * time.Second })
			var err error
			if tt.method == "GET" {
				_, err = c.GetPullRequest(context.Background(), "o", "r", 7)
			} else {
				err = c.CreateReview(context.Background(), pr, "body", []domain.InlineComment{{Path: "a.go", Line: 1, Body: "x"}})
			}
			assert.Equal(t, tt.wantCalls, calls.Load())
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRetry_ReplaysPOSTBody(t *testing.T) {
	f := newFakeAPI(t)
	var calls atomic.Int32
	f.mux.HandleFunc("POST /repos/o/r/pulls/7/reviews", scripted(&calls, []int{429, 200}, map[string]string{"Retry-After": "0"}))

	err := f.client(t).CreateReview(context.Background(), pr, "body", []domain.InlineComment{{Path: "a.go", Line: 2, Body: "x"}})
	require.NoError(t, err)
	reqs := f.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, reqs[0].Body, reqs[1].Body)
	assert.Equal(t, "COMMENT", reqs[1].Body["event"])
}

func TestRetry_PerAttemptTimeout(t *testing.T) {
	f := newFakeAPI(t)
	var calls atomic.Int32
	f.mux.HandleFunc("GET /repos/o/r/pulls/7", func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			select { // hang the first attempt past the timeout
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"number": 7})
	})
	f.mux.HandleFunc("GET /repos/o/r/pulls/7/files", paginate(f.URL, []map[string]any{}))

	c := f.client(t, func(o *Options) { o.Timeout = 100 * time.Millisecond })
	_, err := c.GetPullRequest(context.Background(), "o", "r", 7)
	require.NoError(t, err)
	assert.Equal(t, int32(2), calls.Load())
}

func TestRetry_StopsOnContextCancel(t *testing.T) {
	f := newFakeAPI(t)
	var calls atomic.Int32
	f.mux.HandleFunc("GET /repos/o/r/pulls/7", scripted(&calls, []int{503}, nil))

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	c := f.client(t, func(o *Options) { o.BaseBackoff = time.Second; o.MaxRetries = 5 })
	start := time.Now()
	_, err := c.GetPullRequest(ctx, "o", "r", 7)
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.DeadlineExceeded), "got %v", err)
	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, int32(1), calls.Load())
}

func TestRetry_DisabledAndLogsWithoutSecrets(t *testing.T) {
	f := newFakeAPI(t)
	var calls atomic.Int32
	f.mux.HandleFunc("GET /repos/o/r/pulls/7", scripted(&calls, []int{503}, nil))

	_, err := f.client(t, func(o *Options) { o.MaxRetries = -1 }).GetPullRequest(context.Background(), "o", "r", 7)
	require.Error(t, err)
	assert.Equal(t, int32(1), calls.Load())

	var logs bytes.Buffer
	calls.Store(0)
	c := f.client(t, func(o *Options) { o.Logger = slog.New(slog.NewJSONHandler(&logs, nil)); o.MaxRetries = 1 })
	_, err = c.GetPullRequest(context.Background(), "o", "r", 7)
	require.Error(t, err)
	assert.Equal(t, int32(2), calls.Load())
	assert.Contains(t, logs.String(), `"msg":"github api: retrying"`)
	assert.Contains(t, logs.String(), `"status":503`)
	assert.NotContains(t, logs.String(), testToken)
}
