package main

import (
	"encoding/json"
	"fmt"
	"os"
)

// prEvent is the subset of a pull_request event payload the reviewer uses.
type prEvent struct {
	PullRequest struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Base   struct {
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	} `json:"pull_request"`
}

func readEvent(path string) (prEvent, error) {
	var ev prEvent
	raw, err := os.ReadFile(path) //nolint:gosec // G304: GITHUB_EVENT_PATH or the operator's -event flag
	if err != nil {
		return ev, fmt.Errorf("read event: %w", err)
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		return ev, fmt.Errorf("parse event %s: %w", path, err)
	}
	return ev, nil
}
