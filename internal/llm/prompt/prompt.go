package prompt

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"strings"
	"text/template"

	"github.com/Maria-Bordunova/ai-reviewer/internal/diff"
	"github.com/Maria-Bordunova/ai-reviewer/internal/domain"
)

// PromptVersion identifies the prompt templates; it is shown in the review summary.
// Bump it whenever templates/*.tmpl or the rendering below change.
const PromptVersion = "v1"

// DefaultMaxFindings caps findings per batch when Input.MaxFindings is not set.
const DefaultMaxFindings = 20

//go:embed templates/*.tmpl
var templatesFS embed.FS

var tmpl = template.Must(template.New("").Option("missingkey=error").ParseFS(templatesFS, "templates/*.tmpl"))

// File is one changed file rendered for the prompt.
type File struct {
	Path string
	Diff string // numbered patch, see diff.File.Numbered
}

// RenderFile parses the file's patch and renders it with new-version line numbers.
func RenderFile(f domain.ChangedFile) (File, error) {
	d, err := diff.Parse(f.Path, f.Patch)
	if err != nil {
		return File{}, err
	}
	return File{Path: f.Path, Diff: d.Numbered()}, nil
}

// Input is everything one LLM call is built from.
type Input struct {
	Title, Body    string // untrusted: written by the PR author
	Files          []File // untrusted
	Rules          string // project rules from the config
	LinterFindings []domain.Finding
	Language       string // language code from the config, e.g. "ru"
	MaxFindings    int
}

// Prompt is the rendered pair of messages.
type Prompt struct {
	System string // instructions only: never contains PR content
	User   string // delimited data blocks
	Nonce  string // delimiter nonce
}

// Build renders the system and user messages.
//
// The delimiter nonce is derived from the content it encloses, so a PR author
// cannot predict it and forge a closing delimiter inside their own text: changing
// the text changes the nonce.
func Build(in Input) (Prompt, error) {
	if in.MaxFindings <= 0 {
		in.MaxFindings = DefaultMaxFindings
	}
	nonce := nonceFor(in)

	var sys, user bytes.Buffer
	if err := tmpl.ExecuteTemplate(&sys, "system.tmpl", map[string]any{
		"Nonce":       nonce,
		"Language":    LanguageName(in.Language),
		"MaxFindings": in.MaxFindings,
	}); err != nil {
		return Prompt{}, fmt.Errorf("prompt: render system: %w", err)
	}
	if err := tmpl.ExecuteTemplate(&user, "user.tmpl", map[string]any{
		"Nonce":          nonce,
		"Rules":          strings.TrimSpace(in.Rules),
		"LinterFindings": in.LinterFindings,
		"Title":          oneLine(in.Title),
		"Body":           strings.TrimSpace(in.Body),
		"Files":          in.Files,
	}); err != nil {
		return Prompt{}, fmt.Errorf("prompt: render user: %w", err)
	}
	return Prompt{System: sys.String(), User: user.String(), Nonce: nonce}, nil
}

func nonceFor(in Input) string {
	h := sha256.New()
	write := func(s string) {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	write(PromptVersion)
	write(in.Title)
	write(in.Body)
	write(in.Rules)
	for _, f := range in.Files {
		write(f.Path)
		write(f.Diff)
	}
	for _, f := range in.LinterFindings {
		write(fmt.Sprintf("%s:%d:%s", f.Path, f.Line, f.Message))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

var languages = map[string]string{
	"ru": "Russian", "en": "English", "de": "German", "fr": "French", "es": "Spanish",
	"it": "Italian", "pt": "Portuguese", "uk": "Ukrainian", "zh": "Chinese", "ja": "Japanese",
	"ko": "Korean", "tr": "Turkish", "pl": "Polish",
}

// LanguageName maps a language code to its English name; unknown values are used as is.
func LanguageName(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if name, ok := languages[c]; ok {
		return name
	}
	if c == "" {
		return "English"
	}
	return strings.TrimSpace(code)
}
