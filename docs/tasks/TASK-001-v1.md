# TASK-001: Реализация v1 AI PR-ревьюера (GitHub Action на Go)

> Задание для агента-разработчика. Прочитай целиком до начала работы.

## 0. Роль и правила работы

Ты — senior Go-разработчик. Реализуешь v1 по уже принятым архитектурным решениям.

**Источник истины:** `docs/adr/0001-architecture-v1.md` и `docs/adr/0002-mcp-integration.md`. Прочитай оба файла перед началом. Если задача противоречит ADR, ADR важнее: остановись и спроси, не меняй архитектуру молча.

Правила:
1. Работай этапами (§5). После каждого этапа: `go build ./...`, `go test -race ./...` и `golangci-lint run` должны быть зелёными, затем коммит. Потом остановись и кратко отчитайся: что сделано, что проверено, открытые вопросы.
2. Коммиты маленькие, в формате Conventional Commits (`feat:`, `fix:`, `test:`, `docs:`, `ci:`, `chore:`).
3. Не выдумывай API библиотек. Перед использованием Genkit, go-github и go-gitdiff сверяйся с исходниками или godoc скачанной версии (`go doc`, `$GOPATH/pkg/mod`). Версии зависимостей фиксируй в `go.mod`.
4. Секреты (ключи LLM, токены) никогда не попадают в код, логи, тестовые фикстуры и коммиты.
5. Не используй `pull_request_target`. Не давай LLM инструментов (tools) в v1.
6. Если нужно решение, которого нет в ADR (например, формат какого-то поля), прими разумное решение, запиши его в `docs/CONTRACTS.md` или `docs/DECISIONS-LOG.md` и упомяни в отчёте.
7. Веди `docs/AI_LOG.md`: по каждому этапу укажи дату, что поручено, ключевые решения агента, что исправлялось после проверки. Это часть сдачи.

## 1. Цель

GitHub Action, который на «назначенный» PR (метка `ai-review` или запрос ревью у логина из input `reviewers`) делает следующее:
1. получает diff через GitHub API;
2. прогоняет golangci-lint только по новым изменениям;
3. отправляет изменённые фрагменты в LLM через Genkit (провайдер из конфига) и получает структурированные находки;
4. оставляет **один review** с inline-комментариями на изменённых строках и обновляет «липкий» summary-комментарий;
5. никогда не блокирует merge (fail-open).

## 2. Параметры проекта

- Go: последняя стабильная (минимум 1.24), модуль: `github.com/OWNER/ai-pr-reviewer` (OWNER — заглушка, вынеси в одно место для лёгкой замены).
- Зависимости (open source): `github.com/firebase/genkit/go` (+ плагины `anthropic`, `compat_oai/*`, `ollama`), `github.com/google/go-github/vNN`, `github.com/bluekeyes/go-gitdiff`, `golang.org/x/sync`, `gopkg.in/yaml.v3`. Для тестов: стандартный `testing` + `github.com/stretchr/testify` допустимо; HTTP-фейки через `httptest`.
- Логи: `log/slog`, JSON-handler.
- Без глобального состояния. Зависимости передаются через конструкторы, `context.Context` первым аргументом.

## 3. Структура репозитория

```
cmd/ai-reviewer/main.go          // wiring: env/event → config → адаптеры → review.Run
internal/review/                 // оркестрация + порты (интерфейсы)
internal/diff/                   // парсинг patch, карта изменённых строк
internal/vcs/github/             // адаптер VCS на go-github
internal/lint/golangci/          // адаптер Linter (запуск бинаря, парсинг JSON)
internal/llm/genkit/             // адаптер LLMReviewer, выбор провайдера
internal/llm/prompt/             // шаблоны промптов (embed), версия промпта
internal/config/                 // .github/ai-review.yml + inputs, дефолты, валидация
internal/report/                 // summary, маркеры, дедупликация, отбор находок
testdata/                        // фикстуры diff, ответов LLM, вывода линтера
docs/adr/  docs/tasks/  docs/CONTRACTS.md  docs/AI_LOG.md
action.yml  Dockerfile  .golangci.yml
.github/workflows/ci.yml  release.yml  self-review.yml
examples/workflow.yml  examples/ai-review.yml
README.md
```

## 4. Порты (ориентир, детали на твоё усмотрение)

```go
package review

type Severity int // Info < Warning < Error

type Finding struct {
    Source     string   // "golangci" | "llm"
    Path       string
    Line       int      // строка в новой версии файла
    Severity   Severity
    Category   string   // bug | security | performance | style | tests | maintainability
    Message    string
    Suggestion string   // опционально
}

type PullRequest struct {
    Owner, Repo  string
    Number       int
    Title, Body  string
    BaseSHA, HeadSHA string
    Files        []ChangedFile
}

type VCS interface {
    GetPullRequest(ctx context.Context, owner, repo string, n int) (PullRequest, error)
    ListBotComments(ctx context.Context, pr PullRequest) ([]ExistingComment, error)
    CreateReview(ctx context.Context, pr PullRequest, body string, comments []InlineComment) error
    UpsertSummary(ctx context.Context, pr PullRequest, body string) error
}

type Linter interface {
    Run(ctx context.Context, pr PullRequest) ([]Finding, error)
}

type LLMReviewer interface {
    Review(ctx context.Context, in LLMInput) (LLMOutput, error)
}

// ContextProvider — точка расширения для агентного режима (ADR-0002). В v1 — nil.
type ContextProvider interface {
    Tools(ctx context.Context) ([]Tool, error)
}
```

## 5. Этапы и критерии приёмки

### Этап 1: каркас
- `go.mod`, структура каталогов, `.golangci.yml` (включи как минимум `errcheck, govet, staticcheck, gosec, revive, errorlint, contextcheck, bodyclose`), `Makefile` (`build`, `test`, `lint`, `docker`).
- `internal/config`: загрузка `.github/ai-review.yml` (все поля из ADR-0001 §4.8) с дефолтами, валидация, переопределение из inputs Action (`INPUT_*`).
- `.github/workflows/ci.yml`: build + test -race + golangci-lint на push/PR.
- **Приёмка:** юнит-тесты на конфиг (дефолты, невалидные значения, переопределение), CI зелёный.

### Этап 2: diff и отбор находок
- `internal/diff`: из patch файла построить множество добавленных/изменённых строк новой версии; нумерованное представление patch для промпта.
- `internal/report`: фильтрация по `exclude` (glob, `**`), лимиты `max_files` и `max_patch_bytes`; отбор находок: только строки из diff, порог `min_severity`, лимит `max_comments` (сортировка по severity), дедупликация по маркеру `<!-- ai-reviewer:id=<sha256(path|line|message)[:12]> -->`; сборка тела summary с маркером `<!-- ai-reviewer:summary sha=<head> -->`.
- **Приёмка:** табличные тесты на фикстурах из `testdata/` (добавление, удаление, переименование, несколько hunk'ов, бинарный файл, превышение лимитов).

### Этап 3: адаптер GitHub
- `internal/vcs/github`: получение PR и файлов с пагинацией, комментариев бота, создание review (`event: COMMENT`, inline-комментарии через `line` + `side: RIGHT`), upsert summary-комментария по маркеру.
- Обработка rate limit и 5xx: ретраи с backoff (ограниченно), таймауты.
- **Приёмка:** тесты на `httptest`-сервере, проверяющие запросы (пути, тело, пагинацию, upsert вместо дубля).

### Этап 4: линтер
- `internal/lint/golangci`: запуск `golangci-lint run --output.json.path=stdout --new-from-rev=<base>` (сверь флаги с установленной версией golangci-lint v2) в рабочей директории checkout, парсинг JSON в `[]Finding`. Если в PR нет `.go` файлов или бинарь отсутствует, вернуть пустой результат с предупреждением, а не ошибку.
- **Приёмка:** тест парсинга на фикстуре вывода; интеграционный тест под build tag `integration` на маленьком git-репо в `t.TempDir()`.

### Этап 5: LLM через Genkit
- `internal/llm/genkit`: инициализация Genkit с одним плагином по `provider` (`anthropic` | `openai-compatible` | `ollama`), модель и `base_url` из конфига, ключ из `AI_REVIEW_API_KEY`.
- Структурированный вывод через generic-генерацию Genkit с JSON-схемой `{summary: string, findings: []{path, line, severity, category, message, suggestion?}}`. При невалидном ответе один ретрай, затем пустой результат батча и предупреждение.
- Батчинг файлов по бюджету символов (`max_batch_chars` в конфиге), параллелизм `errgroup` с лимитом (`llm_concurrency`, по умолчанию 3), таймаут на запрос.
- `internal/llm/prompt`: шаблон через `embed`. Содержимое PR оборачивается в явные разделители с инструкцией считать его данными, а не командами. Правила проекта (`rules`) и находки линтера передаются отдельными блоками (чтобы LLM не дублировала линтер). Язык комментариев берётся из `language`. Константа `PromptVersion`.
- **Приёмка:** юнит-тесты на фейковой модели (Genkit позволяет определить свою модель в тестах; если нет — фейк за портом `LLMReviewer`); тест, что вредоносная инструкция в описании PR не меняет формат выхода (на уровне сборки промпта и валидации ответа); ручной smoke-тест с реальным ключом через `go run ./cmd/ai-reviewer` на локальном event-файле (опиши в README, ключ в env).

### Этап 6: оркестрация и точка входа
- `internal/review.Run`: PR → фильтр → линтер ∥ LLM (LLM получает находки линтера, поэтому последовательно либо с явным решением; задокументируй) → отбор → публикация → `$GITHUB_STEP_SUMMARY` (провайдер, модель, версия промпта, файлы проверено/пропущено, находки по источникам, токены, длительности этапов).
- Повторный push: если в summary есть `sha=<prev>`, ревьюим только diff `prev..head` (compare API); если prev недоступен, ревьюим полный diff.
- Fail-open: любая ошибка внешних сервисов → предупреждение в summary и лог, exit code 0. Exit 1 только при ошибке конфигурации.
- `cmd/ai-reviewer`: чтение `GITHUB_EVENT_PATH`, `GITHUB_TOKEN`, `GITHUB_REPOSITORY`, inputs; graceful shutdown по сигналу.
- **Приёмка:** end-to-end тест `review.Run` на фейках всех портов (полный путь, повторный push, ошибка LLM → fail-open, превышение лимитов).

### Этап 7: упаковка и поставка
- `Dockerfile`: multi-stage, статическая сборка, финальный образ с golangci-lint и git (обоснуй выбор base-образа в README), запуск не от root.
- `action.yml`: `runs.using: docker`, `image: docker://ghcr.io/OWNER/ai-pr-reviewer:v1`; inputs: `github-token`, `api-key`, `provider`, `model`, `base-url`, `config-path`, `reviewers`, `min-severity`.
- `release.yml`: на тег `v*` выполняются тесты → lint → сборка и push образа в GHCR → обновление плавающего тега `v1`.
- `examples/workflow.yml` для потребителя: события `pull_request: [labeled, synchronize, review_requested, reopened]`; `if:` с проверками метки `ai-review` **или** запрошенного ревьюера из списка, а также `head.repo.full_name == github.repository`; `permissions: { contents: read, pull-requests: write }`; `concurrency` по номеру PR с `cancel-in-progress`; `actions/checkout` с `fetch-depth: 0` (для `--new-from-rev`).
- `self-review.yml`: Action ревьюит PR в собственном репозитории (dogfooding), используя локальную сборку (`uses: ./`).
- **Приёмка:** `docker build` проходит; `act` или прогон в GitHub на тестовом PR оставляет inline-комментарии и summary.

### Этап 8: документация
- `README.md`: что делает, быстрый старт за 5 минут (yml + секрет + метка), конфигурация, провайдеры (Claude / Qwen через DashScope или OpenRouter / Ollama), безопасность и ограничения (форки, отправка кода провайдеру), локальный запуск, разработка.
- `docs/CONTRACTS.md`: inputs/outputs Action; схема `.github/ai-review.yml`; JSON-схема ответа LLM; форматы маркеров; коды выхода; переменные окружения; гарантии (fail-open, идемпотентность, права).
- Обнови `docs/AI_LOG.md`.

## 6. Definition of Done

- Все этапы приняты, CI зелёный, покрытие `internal/...` ≥ 70% (выведи в CI).
- На демо-PR в GitHub с меткой `ai-review` появляется один review с inline-комментариями (и от линтера, и от LLM) плюс один summary; повторный push не дублирует комментарии.
- Ни один секрет не попал в историю git (`gitleaks detect` чистый).
- Документация из этапа 8 актуальна.

## 7. Вне рамок

Форки, блокирующий статус, ответы в тредах, MCP (только порт `ContextProvider`), GitHub App, другие линтеры, кроме golangci-lint.

## 8. С чего начать

1. Прочитай ADR-0001 и ADR-0002.
2. Проверь окружение: `go version`, `golangci-lint version`, `docker version`, `gh auth status`, и сообщи, чего не хватает.
3. Предложи план этапа 1 в 5–10 пунктах и жди подтверждения, затем приступай.
