# AI_LOG

Журнал работы агента-разработчика (Claude Code, модель Claude Opus 5.5) по TASK-001.

## Этап 0: подготовка · 2026-11-29

- **Поручено:** прочитать ADR-0001/0002 и TASK-001, проверить окружение, предложить план этапа 1.
- **Окружение:** go 1.26.5, golangci-lint 2.15.0, git 2.43, make на месте. Docker CLI есть, но daemon недоступен. Не установлены `gh`, `act`, `gitleaks`.
- **Результат:** план этапа 1 из 11 пунктов, утверждён пользователем.

## Этап 1: каркас · 2026-11-29

- **Поручено:** `go.mod`, структура каталогов, `.golangci.yml`, `Makefile`, `internal/config` (загрузка, дефолты, валидация, inputs), CI, тесты на конфиг.
- **Сделано:**
  - модуль `github.com/OWNER/ai-pr-reviewer` (go 1.26) и каталоги по TASK-001 §3 с `doc.go`;
  - `internal/review/ports.go`: `Severity`, `Finding`, `PullRequest`, `ChangedFile`, порты `VCS`/`Linter`/`LLMReviewer`/`ContextProvider` (последний без реализации, ADR-0002);
  - `internal/config`: `Default`, `Parse` (строгий YAML), `Load`, `ApplyInputs`, `Validate` (все ошибки через `errors.Join`), `Resolve`;
  - заглушка `cmd/ai-reviewer`: slog JSON, graceful-shutdown context, exit 1 при ошибке конфигурации;
  - `.golangci.yml` (v2), `Makefile` (`build/test/cover/lint/docker/rename-owner`), `.github/workflows/ci.yml` (build, test -race, покрытие `internal/...` в step summary, golangci-lint-action);
  - `docs/CONTRACTS.md` (схема конфига, inputs, коды выхода), `docs/DECISIONS-LOG.md`.
- **Ключевые решения:** см. DECISIONS-LOG §«Этап 1». Главные: config зависит от review, а не наоборот; пользовательский `exclude` дополняет встроенный; неизвестные ключи YAML дают ошибку; поддерживаются обе формы `INPUT_BASE-URL` и `INPUT_BASE_URL`.
- **Проверено:** `go build ./...`, `go test -race ./...` (config 98.9 %, review 100 %), `golangci-lint run` дал 0 issues. Smoke-тест бинаря: дефолты дают exit 0, `INPUT_PROVIDER=gemini` даёт exit 1.
- **Исправлено после проверки:** избыточная ветка `errors.Is` в `main` (обе ветки возвращали 1); `xargs -r` в `rename-owner`.
- **Версии actions** сверены через `git ls-remote`: checkout v7.0.1, setup-go v7.1.0, golangci-lint-action v9.3.0.
- **После ревью пользователя:** OWNER-заглушка заменена реальным репозиторием `Maria-Bordunova/ai-reviewer` (найден через SSH-алиас `github.com-ai-reviewer`), цель `rename-owner` удалена как ненужная. Выбор модели по умолчанию отложен до этапа 5. Переход на `go.yaml.in/yaml/v3` одобрен. Установка Docker daemon, gh, act и gitleaks перенесена на время после этапа 6.
