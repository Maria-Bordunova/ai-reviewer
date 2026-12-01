Sample input for the local LLM smoke run (`go run ./cmd/ai-reviewer -event … -diff …`).
`pr.diff` deliberately contains bugs: SQL injection, nil map write, data race,
swallowed error and a wrong cache key.
