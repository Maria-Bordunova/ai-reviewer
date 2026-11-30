// Package glob matches slash-separated paths against glob patterns with "**" support.
//
// Rules:
//   - each segment uses path.Match syntax (*, ?, [...]); "*" never crosses "/";
//   - a "**" segment matches zero or more whole segments;
//   - a pattern without "/" matches the base name at any depth
//     (gitignore-like: "*.md" == "**/*.md");
//   - a leading "./" or "/" in the pattern or the path is ignored.
package glob

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Validate reports whether pattern is syntactically valid.
func Validate(pattern string) error {
	p := normalize(pattern)
	if p == "" {
		return errors.New("empty pattern")
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("bad pattern %q: %w", pattern, err)
		}
	}
	return nil
}

// Match reports whether name matches pattern. Invalid patterns never match.
func Match(pattern, name string) bool {
	p, n := normalize(pattern), normalize(name)
	if p == "" || n == "" {
		return false
	}
	if !strings.Contains(p, "/") {
		p = "**/" + p
	}
	return matchSegments(strings.Split(p, "/"), strings.Split(n, "/"))
}

// MatchAny reports whether name matches at least one of patterns.
func MatchAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if Match(p, name) {
			return true
		}
	}
	return false
}

func normalize(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "./")
	return strings.TrimPrefix(s, "/")
}

func matchSegments(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			// Collapse consecutive "**" and try every possible split point.
			for len(pat) > 0 && pat[0] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 0 {
				return true
			}
			for i := 0; i <= len(name); i++ {
				if matchSegments(pat, name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], name[0])
		if err != nil || !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}
