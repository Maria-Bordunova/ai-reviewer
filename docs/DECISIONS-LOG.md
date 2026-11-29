# Журнал решений (вне ADR)

Решения, которых нет в ADR-0001/0002, принятые при реализации. Формат: дата, этап, решение, обоснование.

## 2026-11-29 · Этап 1

1. **OWNER-заглушка.** Путь модуля `github.com/OWNER/ai-pr-reviewer`, имя образа `ghcr.io/$(OWNER)/ai-pr-reviewer` в Makefile. Замена одной командой: `make rename-owner OWNER=<github-owner>` (`go mod edit -module` + `sed` по импортам и `ghcr.io/OWNER/`).
2. **Направление зависимостей.** `internal/config` импортирует `internal/review` (тип `Severity`), а не наоборот. `review.Run` (этап 6) будет принимать собственные `review.Options`, а `cmd/` маппит в них `config.Config`. Так ядро не зависит от формата конфигурации, и нет цикла импортов.
3. **`Severity`.** `Info=1 < Warning=2 < Error=3`, нулевое значение невалидно (неустановленный уровень ловит валидация). Реализует `encoding.TextMarshaler/TextUnmarshaler`, поэтому одинаково декодируется из YAML и JSON (ответ LLM).
4. **Дополнительные поля конфига** (кроме перечисленных в ADR-0001 §4.8): `max_patch_bytes` (64 KiB), `max_batch_chars` (60 000), `llm_concurrency` (3), `request_timeout` (120s), `reviewers` ([]). Значения из примера ADR стали дефолтами: `provider: anthropic`, `language: ru`, `min_severity: warning`, `max_comments: 20`, `max_files: 50`, `linters.golangci: true`.
5. **Модель по умолчанию** (`claude-sonnet-4-5`, как в ADR) подставляется только для `provider: anthropic`. Для `openai-compatible` и `ollama` модель обязательна, для `openai-compatible` обязателен ещё и `base_url`.
6. **`exclude`.** Встроенный список (`vendor/**`, `**/*.pb.go`, `**/*_gen.go`, lock-файлы) применяется всегда, а пользовательский `exclude` **дополняет** его, а не заменяет. Дефолт пользовательского списка пустой. Синтаксис glob: сегменты `path.Match` плюс `**`; валидируется при загрузке.
7. **Строгий YAML.** Неизвестные ключи дают ошибку (`KnownFields(true)`), чтобы опечатка не откатывала значение к дефолту молча. Пустой файл или файл только с комментариями означает дефолты. Отсутствующий файл тоже не ошибка.
8. **Inputs.** Для Docker-actions GitHub сохраняет дефис в имени (`INPUT_BASE-URL`), поэтому принимаются обе формы, `INPUT_BASE-URL` и `INPUT_BASE_URL` (вторая удобна для локального запуска). Пустые inputs игнорируются. `reviewers` разделяется запятыми или переводами строк, ведущий `@` отбрасывается.
9. **Коды выхода.** `1` только при ошибке конфигурации (всё, что возвращает `config.Resolve`, обёрнуто в `config.ErrInvalid`), иначе `0`.
10. **YAML-библиотека.** Используется `gopkg.in/yaml.v3`, как указано в задаче. Upstream архивирован, поддерживаемый форк называется `go.yaml.in/yaml/v3` (уже приходит транзитивно через testify). Переход возможен заменой импорта, API совместим.
