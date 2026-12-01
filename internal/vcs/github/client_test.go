package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/review"
)

const testToken = "test-token-not-a-secret"

// recorded is a request seen by the fake API.
type recorded struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

// fakeAPI is an httptest server with a mux and a request log.
type fakeAPI struct {
	*httptest.Server
	mux  *http.ServeMux
	mu   sync.Mutex
	reqs []recorded
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{mux: http.NewServeMux()}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recorded{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &rec.Body)
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, rec)
		f.mu.Unlock()
		f.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAPI) requests() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.reqs...)
}

func (f *fakeAPI) client(t *testing.T, mod ...func(*Options)) *Client {
	t.Helper()
	opts := Options{
		Token:       testToken,
		BaseURL:     f.URL,
		BotLogin:    DefaultBotLogin,
		Timeout:     2 * time.Second,
		BaseBackoff: time.Millisecond,
		MaxWait:     time.Second,
	}
	for _, m := range mod {
		m(&opts)
	}
	c, err := New(opts)
	require.NoError(t, err)
	return c
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// paginate serves pages of items with GitHub-style Link headers.
func paginate(base string, pages ...[]map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page := 1
		_, _ = fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
		if page < len(pages) {
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d&per_page=100>; rel="next"`, base, r.URL.Path, page+1))
		}
		writeJSON(w, http.StatusOK, pages[page-1])
	}
}

var pr = domain.PullRequest{Owner: "o", Repo: "r", Number: 7, HeadSHA: "headsha"}

func TestNew_RequiresToken(t *testing.T) {
	_, err := New(Options{})
	require.Error(t, err)
}

func TestGetPullRequest_PaginatesFiles(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /repos/o/r/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"number": 7, "title": "Add ctx", "body": "desc",
			"base": map[string]any{"sha": "base1"}, "head": map[string]any{"sha": "head1"},
		})
	})
	f.mux.HandleFunc("GET /repos/o/r/pulls/7/files", paginate(f.URL,
		[]map[string]any{
			{"filename": "a.go", "status": "modified", "patch": "@@ -1 +1 @@\n-a\n+b", "additions": 1, "deletions": 1},
			{"filename": "img.png", "status": "added"},
		},
		[]map[string]any{
			{"filename": "new.go", "previous_filename": "old.go", "status": "renamed", "patch": "@@ -1 +1 @@\n-x\n+y"},
		},
	))

	got, err := f.client(t).GetPullRequest(context.Background(), "o", "r", 7)
	require.NoError(t, err)
	assert.Equal(t, domain.PullRequest{
		Owner: "o", Repo: "r", Number: 7, Title: "Add ctx", Body: "desc", BaseSHA: "base1", HeadSHA: "head1",
		Files: []domain.ChangedFile{
			{Path: "a.go", Status: domain.FileModified, Patch: "@@ -1 +1 @@\n-a\n+b", Additions: 1, Deletions: 1},
			{Path: "img.png", Status: domain.FileAdded},
			{Path: "new.go", PreviousPath: "old.go", Status: domain.FileRenamed, Patch: "@@ -1 +1 @@\n-x\n+y"},
		},
	}, got)

	reqs := f.requests()
	require.Len(t, reqs, 3)
	assert.Equal(t, "per_page=100", reqs[1].Query)
	assert.Equal(t, "page=2&per_page=100", reqs[2].Query)
	for _, r := range reqs {
		assert.Equal(t, "Bearer "+testToken, r.Auth)
	}
}

func TestGetPullRequest_Errors(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /repos/o/r/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	})
	_, err := f.client(t).GetPullRequest(context.Background(), "o", "r", 7)
	require.ErrorContains(t, err, "get pull request o/r#7")

	f.mux.HandleFunc("GET /repos/o/r/pulls/8", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"number": 8})
	})
	f.mux.HandleFunc("GET /repos/o/r/pulls/8/files", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": "too many files"})
	})
	_, err = f.client(t).GetPullRequest(context.Background(), "o", "r", 8)
	require.ErrorContains(t, err, "list files of o/r#8")
}

func user(login string) map[string]any { return map[string]any{"login": login} }

func TestListBotComments_FiltersByMarkerAndAuthor(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /repos/o/r/pulls/7/comments", paginate(f.URL,
		[]map[string]any{
			{"id": 1, "path": "a.go", "line": 3, "body": "x\n<!-- ai-reviewer:id=0123456789ab -->", "user": user(DefaultBotLogin)},
			{"id": 2, "path": "a.go", "line": 4, "body": "human remark", "user": user("alice")},
		},
		[]map[string]any{
			{"id": 3, "path": "b.go", "original_line": 9, "body": "<!-- ai-reviewer:id=ba9876543210 -->", "user": user(DefaultBotLogin)},
			{"id": 4, "path": "b.go", "line": 1, "body": "quoting <!-- ai-reviewer:id=ffffffffffff -->", "user": user("mallory")},
		},
	))
	f.mux.HandleFunc("GET /repos/o/r/issues/7/comments", paginate(f.URL,
		[]map[string]any{
			{"id": 10, "body": "<!-- ai-reviewer:summary sha=abc1234 -->\n## AI review", "user": user(DefaultBotLogin)},
			{"id": 11, "body": "LGTM", "user": user("bob")},
		},
	))

	got, err := f.client(t).ListBotComments(context.Background(), pr)
	require.NoError(t, err)
	assert.Equal(t, []domain.ExistingComment{
		{ID: 1, Path: "a.go", Line: 3, Body: "x\n<!-- ai-reviewer:id=0123456789ab -->"},
		{ID: 3, Path: "b.go", Line: 9, Body: "<!-- ai-reviewer:id=ba9876543210 -->"},
		{ID: 10, Body: "<!-- ai-reviewer:summary sha=abc1234 -->\n## AI review"},
	}, got)

	// Without BotLogin any author with a marker counts.
	all, err := f.client(t, func(o *Options) { o.BotLogin = "" }).ListBotComments(context.Background(), pr)
	require.NoError(t, err)
	assert.Len(t, all, 4)
}

func TestListBotComments_Errors(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /repos/o/r/pulls/7/comments", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]any{"message": "Resource not accessible by integration"})
	})
	_, err := f.client(t).ListBotComments(context.Background(), pr)
	require.ErrorContains(t, err, "list review comments of #7")

	f2 := newFakeAPI(t)
	f2.mux.HandleFunc("GET /repos/o/r/pulls/7/comments", paginate(f2.URL, []map[string]any{}))
	f2.mux.HandleFunc("GET /repos/o/r/issues/7/comments", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	})
	_, err = f2.client(t).ListBotComments(context.Background(), pr)
	require.ErrorContains(t, err, "list issue comments of #7")
}

func TestCreateReview_RequestShape(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("POST /repos/o/r/pulls/7/reviews", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"id": 99})
	})

	err := f.client(t).CreateReview(context.Background(), pr, "review body", []domain.InlineComment{
		{Path: "a.go", Line: 3, Body: "c1"},
		{Path: "b/c.go", Line: 10, Body: "c2"},
	})
	require.NoError(t, err)

	reqs := f.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, map[string]any{
		"commit_id": "headsha",
		"body":      "review body",
		"event":     "COMMENT",
		"comments": []any{
			map[string]any{"path": "a.go", "line": float64(3), "side": "RIGHT", "body": "c1"},
			map[string]any{"path": "b/c.go", "line": float64(10), "side": "RIGHT", "body": "c2"},
		},
	}, reqs[0].Body)
}

func TestCreateReview_NothingToPost(t *testing.T) {
	f := newFakeAPI(t)
	require.NoError(t, f.client(t).CreateReview(context.Background(), pr, "", nil))
	assert.Empty(t, f.requests())
}

func TestCreateReview_Error(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("POST /repos/o/r/pulls/7/reviews", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"message": "Line could not be resolved"})
	})
	err := f.client(t).CreateReview(context.Background(), pr, "b", []domain.InlineComment{{Path: "a.go", Line: 1, Body: "x"}})
	require.ErrorContains(t, err, "create review on #7 (1 comments)")
	require.ErrorIs(t, err, review.ErrReviewRejected)
	assert.Len(t, f.requests(), 1, "422 must not be retried")

	f2 := newFakeAPI(t)
	f2.mux.HandleFunc("POST /repos/o/r/pulls/7/reviews", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusForbidden, map[string]any{"message": "Resource not accessible by integration"})
	})
	err = f2.client(t).CreateReview(context.Background(), pr, "b", nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, review.ErrReviewRejected, "only 422 means an invalid review")
}

func TestCompareCommits(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /repos/o/r/compare/prev123...head456", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "ahead",
			"files": []map[string]any{
				{"filename": "a.go", "status": "modified", "patch": "@@ -1 +1 @@\n-x\n+y", "additions": 1, "deletions": 1},
				{"filename": "new.go", "previous_filename": "old.go", "status": "renamed"},
			},
		})
	})
	f.mux.HandleFunc("GET /repos/o/r/compare/gone...head456", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]any{"message": "No common ancestor"})
	})
	c := f.client(t)

	got, err := c.CompareCommits(context.Background(), pr, "prev123", "head456")
	require.NoError(t, err)
	assert.Equal(t, domain.Comparison{Status: domain.CompareAhead, Files: []domain.ChangedFile{
		{Path: "a.go", Status: domain.FileModified, Patch: "@@ -1 +1 @@\n-x\n+y", Additions: 1, Deletions: 1},
		{Path: "new.go", PreviousPath: "old.go", Status: domain.FileRenamed},
	}}, got)

	_, err = c.CompareCommits(context.Background(), pr, "gone", "head456")
	require.ErrorContains(t, err, "compare gone...head456")
}

func TestGetFile(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /repos/o/r/contents/.github/ai-review.yml", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("ref") {
		case "base1":
			writeJSON(w, http.StatusOK, map[string]any{
				"type": "file", "encoding": "base64", "content": "bWF4X2NvbW1lbnRzOiA1Cg==", // "max_comments: 5\n"
			})
		case "dir":
			writeJSON(w, http.StatusOK, []map[string]any{{"type": "file", "name": "x"}})
		case "boom":
			writeJSON(w, http.StatusInternalServerError, map[string]any{"message": "boom"})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
		}
	})
	c := f.client(t, func(o *Options) { o.MaxRetries = -1 })
	ctx := context.Background()

	b, err := c.GetFile(ctx, "o", "r", ".github/ai-review.yml", "base1")
	require.NoError(t, err)
	assert.Equal(t, "max_comments: 5\n", string(b))

	_, err = c.GetFile(ctx, "o", "r", ".github/ai-review.yml", "other")
	require.ErrorIs(t, err, ErrNotFound)

	_, err = c.GetFile(ctx, "o", "r", ".github/ai-review.yml", "dir")
	require.ErrorContains(t, err, "is a directory")

	_, err = c.GetFile(ctx, "o", "r", ".github/ai-review.yml", "boom")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotFound)
}

func TestUpsertSummary(t *testing.T) {
	const summary = "<!-- ai-reviewer:summary sha=feed123 -->\nbody"

	t.Run("updates existing bot summary instead of creating a duplicate", func(t *testing.T) {
		f := newFakeAPI(t)
		f.mux.HandleFunc("GET /repos/o/r/issues/7/comments", paginate(f.URL,
			[]map[string]any{
				{"id": 1, "body": "> <!-- ai-reviewer:summary sha=0dd1234 --> quoted", "user": user(DefaultBotLogin)},
				{"id": 2, "body": "<!-- ai-reviewer:summary sha=0dd1234 -->\nforged", "user": user("mallory")},
			},
			[]map[string]any{
				{"id": 3, "body": "<!-- ai-reviewer:summary sha=0dd1234 -->\nold", "user": user(DefaultBotLogin)},
			},
		))
		f.mux.HandleFunc("PATCH /repos/o/r/issues/comments/3", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"id": 3})
		})

		require.NoError(t, f.client(t).UpsertSummary(context.Background(), pr, summary))
		reqs := f.requests()
		require.Len(t, reqs, 3)
		last := reqs[2]
		assert.Equal(t, "PATCH", last.Method)
		assert.Equal(t, "/repos/o/r/issues/comments/3", last.Path)
		assert.Equal(t, map[string]any{"body": summary}, last.Body)
	})

	t.Run("creates when absent", func(t *testing.T) {
		f := newFakeAPI(t)
		f.mux.HandleFunc("GET /repos/o/r/issues/7/comments", paginate(f.URL,
			[]map[string]any{{"id": 1, "body": "LGTM", "user": user("bob")}},
		))
		f.mux.HandleFunc("POST /repos/o/r/issues/7/comments", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusCreated, map[string]any{"id": 5})
		})

		require.NoError(t, f.client(t).UpsertSummary(context.Background(), pr, summary))
		reqs := f.requests()
		require.Len(t, reqs, 2)
		assert.Equal(t, "POST", reqs[1].Method)
		assert.Equal(t, "/repos/o/r/issues/7/comments", reqs[1].Path)
		assert.Equal(t, map[string]any{"body": summary}, reqs[1].Body)
	})

	t.Run("errors are wrapped", func(t *testing.T) {
		f := newFakeAPI(t)
		f.mux.HandleFunc("GET /repos/o/r/issues/7/comments", paginate(f.URL,
			[]map[string]any{{"id": 3, "body": "<!-- ai-reviewer:summary -->", "user": user(DefaultBotLogin)}},
		))
		f.mux.HandleFunc("PATCH /repos/o/r/issues/comments/3", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusForbidden, map[string]any{"message": "forbidden"})
		})
		require.ErrorContains(t, f.client(t).UpsertSummary(context.Background(), pr, summary), "update summary comment 3")

		f2 := newFakeAPI(t)
		f2.mux.HandleFunc("GET /repos/o/r/issues/7/comments", paginate(f2.URL, []map[string]any{}))
		f2.mux.HandleFunc("POST /repos/o/r/issues/7/comments", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusForbidden, map[string]any{"message": "forbidden"})
		})
		require.ErrorContains(t, f2.client(t).UpsertSummary(context.Background(), pr, summary), "create summary comment on #7")

		f3 := newFakeAPI(t)
		f3.mux.HandleFunc("GET /repos/o/r/issues/7/comments", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
		})
		require.ErrorContains(t, f3.client(t).UpsertSummary(context.Background(), pr, summary), "list issue comments")
	})
}

func TestBaseURLWithoutTrailingSlash(t *testing.T) {
	f := newFakeAPI(t)
	f.mux.HandleFunc("GET /api/v3/repos/o/r/pulls/7", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"number": 7})
	})
	f.mux.HandleFunc("GET /api/v3/repos/o/r/pulls/7/files", paginate(f.URL, []map[string]any{}))
	c := f.client(t, func(o *Options) { o.BaseURL = strings.TrimSuffix(f.URL, "/") + "/api/v3" })
	_, err := c.GetPullRequest(context.Background(), "o", "r", 7)
	require.NoError(t, err)
}
