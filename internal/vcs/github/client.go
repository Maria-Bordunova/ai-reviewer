// Package github implements the review.VCS port on top of google/go-github.
//
// Retries and timeouts live in an http.RoundTripper below go-github (retry.go),
// so every API call gets the same policy.
package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	gh "github.com/google/go-github/v93/github"

	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
	"github.com/Maria-Bordunova/ai-reviewer/internal/report"
	"github.com/Maria-Bordunova/ai-reviewer/internal/review"
)

// DefaultBotLogin is the author of comments posted with the built-in GITHUB_TOKEN.
const DefaultBotLogin = "github-actions[bot]"

// markerPrefix is common to all hidden markers of the reviewer.
const markerPrefix = "<!-- ai-reviewer:"

const perPage = 100

// Options configures the adapter. Zero values get sensible defaults.
type Options struct {
	Token   string // GITHUB_TOKEN; never logged
	BaseURL string // GITHUB_API_URL, e.g. https://api.github.com/ (GHES: https://host/api/v3/)
	// BotLogin restricts which comments are treated as ours. Empty means "any author":
	// then only the hidden markers identify the bot's comments.
	BotLogin    string
	Timeout     time.Duration // per HTTP attempt, default 30s
	MaxRetries  int           // default 3; negative disables retries
	BaseBackoff time.Duration // default 1s, doubled on each retry
	MaxWait     time.Duration // longest wait between attempts, default 60s
	Logger      *slog.Logger
	Transport   http.RoundTripper // for tests; default http.DefaultTransport
}

// Client implements review.VCS on top of go-github.
type Client struct {
	gh       *gh.Client
	botLogin string
}

var _ review.VCS = (*Client)(nil)

// New creates the adapter.
func New(opts Options) (*Client, error) {
	if opts.Token == "" {
		return nil, errors.New("github: token is required")
	}
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}
	switch {
	case opts.MaxRetries == 0:
		opts.MaxRetries = 3
	case opts.MaxRetries < 0:
		opts.MaxRetries = 0
	}
	if opts.BaseBackoff == 0 {
		opts.BaseBackoff = time.Second
	}
	if opts.MaxWait == 0 {
		opts.MaxWait = 60 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Transport == nil {
		opts.Transport = http.DefaultTransport
	}

	transport := &retryTransport{
		base:        opts.Transport,
		maxRetries:  opts.MaxRetries,
		baseBackoff: opts.BaseBackoff,
		maxWait:     opts.MaxWait,
		timeout:     opts.Timeout,
		log:         opts.Logger,
	}
	clientOpts := []gh.ClientOptionsFunc{
		gh.WithAuthToken(opts.Token),
		gh.WithHTTPClient(&http.Client{Transport: transport}),
		gh.WithUserAgent("ai-pr-reviewer"),
	}
	if opts.BaseURL != "" {
		u := opts.BaseURL
		if !strings.HasSuffix(u, "/") {
			u += "/"
		}
		clientOpts = append(clientOpts, gh.WithURLs(&u, &u))
	}
	c, err := gh.NewClient(clientOpts...)
	if err != nil {
		return nil, fmt.Errorf("github: create client: %w", err)
	}
	return &Client{gh: c, botLogin: opts.BotLogin}, nil
}

// GetPullRequest fetches PR metadata and all changed files (paginated).
func (c *Client) GetPullRequest(ctx context.Context, owner, repo string, n int) (domain.PullRequest, error) {
	pr, _, err := c.gh.PullRequests.Get(ctx, owner, repo, n)
	if err != nil {
		return domain.PullRequest{}, fmt.Errorf("github: get pull request %s/%s#%d: %w", owner, repo, n, err)
	}
	out := domain.PullRequest{
		Owner:   owner,
		Repo:    repo,
		Number:  n,
		Title:   pr.GetTitle(),
		Body:    pr.GetBody(),
		BaseSHA: pr.GetBase().GetSHA(),
		HeadSHA: pr.GetHead().GetSHA(),
	}
	for f, err := range c.gh.PullRequests.ListFilesIter(ctx, owner, repo, n, &gh.ListOptions{PerPage: perPage}) {
		if err != nil {
			return domain.PullRequest{}, fmt.Errorf("github: list files of %s/%s#%d: %w", owner, repo, n, err)
		}
		out.Files = append(out.Files, changedFile(f))
	}
	return out, nil
}

// ListBotComments returns the bot's inline review comments and its issue comments
// (the summary has an empty Path). A comment is ours if it carries a reviewer
// marker and, when BotLogin is set, is authored by that login.
func (c *Client) ListBotComments(ctx context.Context, pr domain.PullRequest) ([]domain.ExistingComment, error) {
	var out []domain.ExistingComment
	reviewOpts := &gh.PullRequestListCommentsOptions{PerPage: perPage}
	for cm, err := range c.gh.PullRequests.ListCommentsIter(ctx, pr.Owner, pr.Repo, pr.Number, reviewOpts) {
		if err != nil {
			return nil, fmt.Errorf("github: list review comments of #%d: %w", pr.Number, err)
		}
		if !c.isOurs(cm.GetUser(), cm.GetBody()) {
			continue
		}
		line := cm.GetLine()
		if line == 0 { // outdated comment: keep its original anchor
			line = cm.GetOriginalLine()
		}
		out = append(out, domain.ExistingComment{ID: cm.GetID(), Path: cm.GetPath(), Line: line, Body: cm.GetBody()})
	}

	issueComments, err := c.listIssueComments(ctx, pr)
	if err != nil {
		return nil, err
	}
	for _, cm := range issueComments {
		if c.isOurs(cm.GetUser(), cm.GetBody()) {
			out = append(out, domain.ExistingComment{ID: cm.GetID(), Body: cm.GetBody()})
		}
	}
	return out, nil
}

// CreateReview posts a single review with event COMMENT; inline comments are
// anchored by line number on the RIGHT side (new version) at the head commit.
func (c *Client) CreateReview(ctx context.Context, pr domain.PullRequest, body string, comments []domain.InlineComment) error {
	if body == "" && len(comments) == 0 {
		return nil
	}
	drafts := make([]*gh.DraftReviewComment, 0, len(comments))
	for _, cm := range comments {
		drafts = append(drafts, &gh.DraftReviewComment{
			Path: new(cm.Path),
			Line: new(cm.Line),
			Side: new("RIGHT"),
			Body: new(cm.Body),
		})
	}
	req := &gh.PullRequestReviewRequest{
		Event:    new("COMMENT"),
		Comments: drafts,
	}
	if body != "" {
		req.Body = new(body)
	}
	if pr.HeadSHA != "" {
		req.CommitID = new(pr.HeadSHA)
	}
	if _, _, err := c.gh.PullRequests.CreateReview(ctx, pr.Owner, pr.Repo, pr.Number, req); err != nil {
		if statusCode(err) == http.StatusUnprocessableEntity {
			err = fmt.Errorf("%w: %w", review.ErrReviewRejected, err)
		}
		return fmt.Errorf("github: create review on #%d (%d comments): %w", pr.Number, len(comments), err)
	}
	return nil
}

// CompareCommits lists the files changed between base and head. GitHub includes
// at most 300 files in a comparison; a longer list is cut by the API.
func (c *Client) CompareCommits(ctx context.Context, pr domain.PullRequest, base, head string) (domain.Comparison, error) {
	cmp, _, err := c.gh.Repositories.CompareCommits(ctx, pr.Owner, pr.Repo, base, head, nil)
	if err != nil {
		return domain.Comparison{}, fmt.Errorf("github: compare %s...%s: %w", shortSHA(base), shortSHA(head), err)
	}
	out := domain.Comparison{Status: cmp.GetStatus()}
	for _, f := range cmp.Files {
		out.Files = append(out.Files, changedFile(f))
	}
	return out, nil
}

// ErrNotFound is returned by GetFile when the file or ref does not exist.
var ErrNotFound = errors.New("github: not found")

// GetFile returns the content of a file at ref (a SHA, branch or tag).
// It is used to read the configuration from the base branch, so that a pull
// request cannot change the rules it is reviewed with.
func (c *Client) GetFile(ctx context.Context, owner, repo, path, ref string) ([]byte, error) {
	fc, _, _, err := c.gh.Repositories.GetContents(ctx, owner, repo, path, &gh.RepositoryContentGetOptions{Ref: ref})
	if statusCode(err) == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s at %s", ErrNotFound, path, shortSHA(ref))
	}
	if err != nil {
		return nil, fmt.Errorf("github: get %s at %s: %w", path, shortSHA(ref), err)
	}
	if fc == nil {
		return nil, fmt.Errorf("github: %s at %s is a directory", path, shortSHA(ref))
	}
	text, err := fc.GetContent()
	if err != nil {
		return nil, fmt.Errorf("github: decode %s: %w", path, err)
	}
	return []byte(text), nil
}

func statusCode(err error) int {
	if er, ok := errors.AsType[*gh.ErrorResponse](err); ok && er.Response != nil {
		return er.Response.StatusCode
	}
	return 0
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}

func changedFile(f *gh.CommitFile) domain.ChangedFile {
	return domain.ChangedFile{
		Path:         f.GetFilename(),
		PreviousPath: f.GetPreviousFilename(),
		Status:       domain.FileStatus(f.GetStatus()),
		Patch:        f.GetPatch(),
		Additions:    f.GetAdditions(),
		Deletions:    f.GetDeletions(),
	}
}

// UpsertSummary edits the bot's summary comment (found by the summary marker at the
// start of the body) or creates it if absent, so there is always at most one.
func (c *Client) UpsertSummary(ctx context.Context, pr domain.PullRequest, body string) error {
	comments, err := c.listIssueComments(ctx, pr)
	if err != nil {
		return err
	}
	for _, cm := range comments {
		if c.isOurs(cm.GetUser(), cm.GetBody()) && report.IsSummary(cm.GetBody()) {
			if _, _, err := c.gh.Issues.UpdateComment(ctx, pr.Owner, pr.Repo, cm.GetID(), gh.IssueCommentRequest{Body: body}); err != nil {
				return fmt.Errorf("github: update summary comment %d: %w", cm.GetID(), err)
			}
			return nil
		}
	}
	if _, _, err := c.gh.Issues.CreateComment(ctx, pr.Owner, pr.Repo, pr.Number, gh.IssueCommentRequest{Body: body}); err != nil {
		return fmt.Errorf("github: create summary comment on #%d: %w", pr.Number, err)
	}
	return nil
}

func (c *Client) listIssueComments(ctx context.Context, pr domain.PullRequest) ([]*gh.IssueComment, error) {
	var out []*gh.IssueComment
	opts := &gh.IssueListCommentsOptions{PerPage: perPage}
	for cm, err := range c.gh.Issues.ListCommentsIter(ctx, pr.Owner, pr.Repo, pr.Number, opts) {
		if err != nil {
			return nil, fmt.Errorf("github: list issue comments of #%d: %w", pr.Number, err)
		}
		out = append(out, cm)
	}
	return out, nil
}

func (c *Client) isOurs(u *gh.User, body string) bool {
	if !strings.Contains(body, markerPrefix) {
		return false
	}
	return c.botLogin == "" || strings.EqualFold(u.GetLogin(), c.botLogin)
}
