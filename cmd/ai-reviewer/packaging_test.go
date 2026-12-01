package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const repoRoot = "../.."

type actionMeta struct {
	Inputs map[string]struct {
		Required bool    `yaml:"required"`
		Default  *string `yaml:"default"`
	} `yaml:"inputs"`
	Runs struct {
		Using string `yaml:"using"`
		Image string `yaml:"image"`
	} `yaml:"runs"`
}

func readYAML(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, path)) //nolint:gosec // G304: fixed repository files
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(data, v), path)
}

// action.yml is the public interface of the Action: the inputs the binary reads
// (docs/CONTRACTS.md) and the released image.
func TestActionMetadata(t *testing.T) {
	var a actionMeta
	readYAML(t, "action.yml", &a)

	names := make([]string, 0, len(a.Inputs))
	for n := range a.Inputs {
		names = append(names, n)
	}
	slices.Sort(names)
	assert.Equal(t, []string{
		"api-key", "base-url", "config-path", "github-token", "min-severity", "model", "provider", "reviewers",
	}, names)

	for n, in := range a.Inputs {
		assert.False(t, in.Required, "%s: every input is optional (fail-open, config file)", n)
		if n == "github-token" {
			require.NotNil(t, in.Default)
			assert.Equal(t, "${{ github.token }}", *in.Default)
			continue
		}
		// A default would always override .github/ai-review.yml.
		assert.Nil(t, in.Default, "%s must not have a default", n)
	}

	assert.Equal(t, "docker", a.Runs.Using)
	assert.Equal(t, "docker://ghcr.io/maria-bordunova/ai-pr-reviewer:v1", a.Runs.Image)
	assert.Equal(t, strings.ToLower(a.Runs.Image), a.Runs.Image, "GHCR names are lowercase")
}

func TestWorkflowsAreValidYAML(t *testing.T) {
	files := []string{"examples/workflow.yml", ".github/ai-review.yml"}
	wf, err := filepath.Glob(filepath.Join(repoRoot, ".github", "workflows", "*.yml"))
	require.NoError(t, err)
	for _, f := range wf {
		rel, err := filepath.Rel(repoRoot, f)
		require.NoError(t, err)
		files = append(files, rel)
	}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			var v map[string]any
			readYAML(t, f, &v)
			assert.NotEmpty(t, v)
		})
	}

	// The consumer example follows TASK-001 §7: no pull_request_target, minimal permissions.
	var ex struct {
		On          map[string]map[string][]string `yaml:"on"`
		Permissions map[string]string              `yaml:"permissions"`
		Jobs        map[string]struct {
			If    string           `yaml:"if"`
			Steps []map[string]any `yaml:"steps"`
		} `yaml:"jobs"`
	}
	readYAML(t, "examples/workflow.yml", &ex)
	assert.Equal(t, []string{"labeled", "synchronize", "review_requested", "reopened"}, ex.On["pull_request"]["types"])
	assert.NotContains(t, ex.On, "pull_request_target")
	assert.Equal(t, map[string]string{"contents": "read", "pull-requests": "write"}, ex.Permissions)
	job := ex.Jobs["review"]
	assert.Contains(t, job.If, "github.event.pull_request.head.repo.full_name == github.repository")
	assert.Contains(t, job.If, "'ai-review'")
	require.NotEmpty(t, job.Steps)
	with, _ := job.Steps[0]["with"].(map[string]any)
	assert.Equal(t, 0, with["fetch-depth"])
	assert.Equal(t, "${{ github.event.pull_request.head.sha }}", with["ref"])
}
