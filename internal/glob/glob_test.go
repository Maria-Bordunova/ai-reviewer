package glob

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMatch(t *testing.T) {
	tests := []struct {
		pattern, name string
		want          bool
	}{
		{"vendor/**", "vendor/a/b.go", true},
		{"vendor/**", "vendor", true},
		{"vendor/**", "pkg/vendor/a.go", false},
		{"**/vendor/**", "pkg/vendor/a.go", true},
		{"**/*.pb.go", "api/v1/x.pb.go", true},
		{"**/*.pb.go", "x.pb.go", true},
		{"**/*.pb.go", "x.go", false},
		{"*.pb.go", "deep/dir/x.pb.go", true}, // no slash: basename at any depth
		{"*.md", "README.md", true},
		{"docs/*.md", "docs/a.md", true},
		{"docs/*.md", "docs/sub/a.md", false}, // * does not cross /
		{"docs/**/*.md", "docs/a.md", true},
		{"docs/**/*.md", "docs/x/y/a.md", true},
		{"**/mocks/**", "internal/mocks/m.go", true},
		{"**/mocks/**", "internal/mocksx/m.go", false},
		{"a/**/**/b", "a/b", true},
		{"./cmd/*", "cmd/main.go", true},
		{"/cmd/*", "./cmd/main.go", true},
		{"file?.go", "file1.go", true},
		{"file[0-9].go", "filex.go", false},
		{"src/[abc", "src/[abc", false}, // invalid pattern never matches
		{"", "a.go", false},
		{"a.go", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+"~"+tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Match(tt.pattern, tt.name))
		})
	}
}

func TestMatchAny(t *testing.T) {
	assert.True(t, MatchAny([]string{"*.md", "vendor/**"}, "vendor/x.go"))
	assert.False(t, MatchAny([]string{"*.md"}, "main.go"))
	assert.False(t, MatchAny(nil, "main.go"))
}

func TestValidate(t *testing.T) {
	for _, ok := range []string{"**", "vendor/**", "**/*.pb.go", "a/[bc]/d", "./x"} {
		assert.NoError(t, Validate(ok), ok)
	}
	for _, bad := range []string{"", "  ", "src/[abc", "a/b\\"} {
		assert.Error(t, Validate(bad), bad)
	}
}
