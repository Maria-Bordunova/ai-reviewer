package github

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// retryTransport retries transient GitHub API failures with bounded exponential backoff.
//
// Policy (see docs/DECISIONS-LOG.md):
//   - rate limits (429; 403 with Retry-After or X-RateLimit-Remaining: 0) are retried for
//     every method, because GitHub rejected the request without processing it;
//   - 500/502/503/504 and network errors are retried only for idempotent methods:
//     a POST (e.g. create review) may already have been applied, and a retry would duplicate it;
//   - a wait longer than maxWait is not attempted: the error is returned (fail-open upstream).
//
// Every attempt gets its own timeout; the caller's context bounds the total time.
type retryTransport struct {
	base        http.RoundTripper
	maxRetries  int
	baseBackoff time.Duration
	maxWait     time.Duration
	timeout     time.Duration // per attempt; 0 = none
	log         *slog.Logger
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		r := req
		if attempt > 0 && req.Body != nil {
			if req.GetBody == nil {
				return nil, errors.New("github: cannot retry request without GetBody")
			}
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			r = req.Clone(req.Context())
			r.Body = body
		}

		resp, err := t.attempt(r)
		wait, retry := t.decide(req, resp, err, attempt)
		if !retry {
			return resp, err
		}

		status := 0
		if resp != nil {
			status = resp.StatusCode
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
		}
		t.log.WarnContext(req.Context(), "github api: retrying",
			"method", req.Method, "path", req.URL.Path, "status", status,
			"attempt", attempt+1, "wait", wait.String(), "error", errString(err))

		timer := time.NewTimer(wait)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		case <-timer.C:
		}
	}
}

// attempt performs one request with a per-attempt timeout. The timeout's cancel
// is tied to the response body, so reading the body is still covered by it.
func (t *retryTransport) attempt(r *http.Request) (*http.Response, error) {
	if t.timeout <= 0 {
		return t.base.RoundTrip(r)
	}
	ctx, cancel := context.WithTimeout(r.Context(), t.timeout)
	resp, err := t.base.RoundTrip(r.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

func (t *retryTransport) decide(req *http.Request, resp *http.Response, err error, attempt int) (time.Duration, bool) {
	if attempt >= t.maxRetries || req.Context().Err() != nil {
		return 0, false
	}
	backoff := t.baseBackoff << attempt

	var wait time.Duration
	switch {
	case err != nil:
		if !idempotent(req.Method) {
			return 0, false
		}
		wait = backoff
	case isRateLimited(resp):
		wait = t.rateLimitWait(resp, backoff)
	case isServerError(resp.StatusCode) && idempotent(req.Method):
		wait = backoff
	default:
		return 0, false
	}
	if wait > t.maxWait {
		return 0, false
	}
	return wait, true
}

func (t *retryTransport) rateLimitWait(resp *http.Response, backoff time.Duration) time.Duration {
	if s := resp.Header.Get("Retry-After"); s != "" {
		if sec, err := strconv.Atoi(s); err == nil && sec >= 0 {
			return time.Duration(sec) * time.Second
		}
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return max(time.Until(time.Unix(reset, 0))+time.Second, 0)
		}
	}
	return backoff
}

func isRateLimited(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0"
	}
	return false
}

func isServerError(code int) bool {
	switch code {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func idempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete, http.MethodPatch:
		// PATCH is used only to overwrite a comment body: repeating it is harmless.
		return true
	}
	return false
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}
