package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// TriggerLabel marks a pull request as assigned to the AI reviewer (ADR-0001 §4.2).
const TriggerLabel = "ai-review"

type eventLabel struct {
	Name string `json:"name"`
}

type eventUser struct {
	Login string `json:"login"`
}

type eventTeam struct {
	Slug string `json:"slug"`
}

// prEvent is the subset of a pull_request event payload the reviewer uses.
type prEvent struct {
	Action            string    `json:"action"`
	RequestedReviewer eventUser `json:"requested_reviewer"`
	RequestedTeam     eventTeam `json:"requested_team"`
	PullRequest       struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Base   struct {
			SHA string `json:"sha"`
		} `json:"base"`
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
		Labels             []eventLabel `json:"labels"`
		RequestedReviewers []eventUser  `json:"requested_reviewers"`
		RequestedTeams     []eventTeam  `json:"requested_teams"`
	} `json:"pull_request"`
}

// assigned reports whether the pull request is assigned to the reviewer: it has
// the ai-review label, or a review is requested from a login or team listed in
// reviewers. The workflow `if:` applies the same filter to save runner minutes;
// this check keeps a workflow without that filter from reviewing every PR.
func (ev prEvent) assigned(reviewers []string) (bool, string) {
	for _, l := range ev.PullRequest.Labels {
		if strings.EqualFold(l.Name, TriggerLabel) {
			return true, "label " + TriggerLabel
		}
	}
	want := make([]string, 0, len(reviewers))
	for _, r := range reviewers {
		want = append(want, normalizeReviewer(r))
	}
	logins := []string{ev.RequestedReviewer.Login}
	for _, u := range ev.PullRequest.RequestedReviewers {
		logins = append(logins, u.Login)
	}
	teams := []string{ev.RequestedTeam.Slug}
	for _, t := range ev.PullRequest.RequestedTeams {
		teams = append(teams, t.Slug)
	}
	for _, name := range slices.Concat(logins, teams) {
		if name != "" && slices.Contains(want, normalizeReviewer(name)) {
			return true, "review requested from " + name
		}
	}
	return false, ""
}

// normalizeReviewer makes "@Org/Team", "org/team" and "team" comparable with a
// team slug, and logins case-insensitive (GitHub logins are).
func normalizeReviewer(s string) string {
	s = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "@"))
	if _, team, ok := strings.Cut(s, "/"); ok {
		return team
	}
	return s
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
