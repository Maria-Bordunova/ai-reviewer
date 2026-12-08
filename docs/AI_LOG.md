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

## Этап 2: diff и отбор находок · 2026-11-30

- **Поручено:** `internal/diff` (множество добавленных строк, нумерованное представление для промпта); `internal/report` (exclude с `**`, лимиты, отбор находок, дедупликация по маркеру, summary с маркером sha); табличные тесты на фикстурах.
- **Сделано:**
  - ветка `feat/stage-2-diff-report` (новое правило: ветка на этап);
  - `internal/domain`: типы перенесены из `review`, чтобы не было цикла `review ↔ report`;
  - `internal/glob`: `Match`/`MatchAny`/`Validate` с `**`; config валидирует exclude через него;
  - `internal/diff`: `Parse` поверх go-gitdiff v0.9.0 (API сверен через `go doc` и исходники в module cache: `Line.Line` содержит `\n`, `OpContext/OpDelete/OpAdd`), `IsAdded`, `AddedLines`, `Numbered`;
  - `internal/report`: `SelectFiles`, `SelectFindings`, `FindingID`, маркеры, `CommentBody`/`InlineComments`, `SummaryBody`, `SummarySHA`;
  - фикстуры `testdata/diff/*.patch` (добавление, удаление, модификация, несколько hunk'ов, переименование, без `\n` в конце, `\ No newline`, бинарный, мусор) и golden-файл `testdata/report/summary_full.golden.md` (`go test ./internal/report -update`).
- **Ключевые решения:** DECISIONS-LOG №12–20.
- **Проверено:** `go build`, `go test -race ./...` (diff 98.3 %, report 100 %, glob 100 %, config 98.8 %, domain 100 %), `golangci-lint run` дал 0 issues.
- **Исправлено после проверки:** фикстура `no_trailing_newline.patch` была сгенерирована неверно (`printf` повторно применил формат и склеил строки), пересоздана.

## Этап 3: адаптер GitHub · 2026-11-30

- **Поручено:** `internal/vcs/github`: получение PR и файлов с пагинацией, комментарии бота, review (`COMMENT`, `line` + `side: RIGHT`), upsert summary; ретраи на rate limit и 5xx, таймауты; тесты на `httptest`.
- **Сделано:**
  - ветка `feat/stage-3-github-adapter` от `main` после мержа PR #1;
  - go-github v93.0.0. API сверен по `go doc` и исходникам: в v93 `NewClient` принимает опции, `CreateComment` принимает `IssueCommentRequest` по значению, есть итераторы `*Iter` с пагинацией;
  - `client.go`: `New(Options)`, `GetPullRequest`, `ListBotComments` (inline-комментарии и summary), `CreateReview`, `UpsertSummary`;
  - `retry.go`: `http.RoundTripper` с политикой ретраев (DECISIONS-LOG №23) и таймаутом на попытку;
  - тесты на fake API (`httptest` + `ServeMux` с журналом запросов): пути, методы, JSON-тела, пагинация по `Link`, PATCH вместо дубля, фильтр по автору и маркеру, подделанный/процитированный маркер, GHES base URL, полная таблица ретраев, повтор тела POST, таймаут попытки, отмена контекста, отсутствие токена в логах.
- **Ключевые решения:** DECISIONS-LOG №21–27. Отдельно по `language`: по решению пользователя оставлено как есть и описано в CONTRACTS.
- **Проверено:** `go build`, `go test -race ./...` (vcs/github 94.3 %), `golangci-lint run` дал 0 issues.
- **Исправлено после проверки:** в тесте upsert был SHA `old1234`, который не hex, поэтому маркер справедливо не распознавался; govet `inline` потребовал заменить `github.Ptr` на `new(expr)` из Go 1.26.

## Переход на Go 1.27.4 · 2026-11-30

- **Поручено:** перевести проект на Go 1.27.4, который уже установлен в среде.
- **Сделано:** ветка `chore/go-1.27`; `go.mod`: `go 1.27.0` и `toolchain go1.27.4`; `go mod tidy`; применены модернизаторы `go fix` (DECISIONS-LOG №29).
- **Найдено по ходу:** в сессии агента `GOROOT` и первая запись `PATH` указывали на кэшированный toolchain go1.26.5, поэтому на этапах 0–3 агент собирал проект на 1.26.5, хотя в системе стоит 1.27.4. Команды теперь запускаются с `unset GOROOT` и Go 1.27.4 первым в `PATH`.
- **Исправлена регрессия:** `DefaultPath` указывал на `.github/ai-domain.yml` (следствие текстовой замены на этапе 2). Тесты этого не поймали, потому что сравнивали константу саму с собой. Добавлены регрессионные тесты (DECISIONS-LOG №30).
- **Проверено на go1.27.4** (`go env GOVERSION`): `go build`, `go vet`, `go test -race ./...`, `golangci-lint run` (0 issues), `go fix -diff` (пусто).

## Этап 4: линтер · 2026-11-30

- **Поручено:** `internal/lint/golangci`: запуск `golangci-lint run` с JSON-выводом и `--new-from-rev`, парсинг в `[]Finding`, пропуск без ошибки, если нет Go-файлов или бинаря; тест парсинга на фикстуре и интеграционный тест под тегом `integration`.
- **Сделано:**
  - ветка `feat/stage-4-golangci` от `main` после мержа PR #3 (Go 1.27);
  - флаги и формат JSON сверены не по памяти, а прогоном golangci-lint 2.15.0 на временном git-репозитории: обычная находка, ошибка компиляции (`typecheck` с координатами в тексте), пустой `Severity` без правил в конфиге, относительные пути;
  - адаптер с внедряемым `Runner` (юнит-тесты без процессов) и реальным `exec`; проверка наличия базового коммита; анализ только затронутых пакетов;
  - фикстура `testdata/golangci/output.json` собрана из реальных фрагментов вывода и вариантов (абсолютный путь, severity, typecheck без координат);
  - интеграционный тест: реальные git и golangci-lint в `t.TempDir()`; проблема из базового коммита не репортится, новая репортится на строке 10; неизвестная база даёт понятную ошибку;
  - CI: job `integration` (`install-only: true`), а линтер проверяет и файлы с тегом `integration`.
- **Ключевые решения:** DECISIONS-LOG №31–39.
- **Проверено:** `go test -race ./...` (lint/golangci 98 %), `go test -tags integration` (PASS), `golangci-lint run` дал 0 issues.
- **Исправлено после проверки:** gosec G204 на `exec.CommandContext` подавлен с обоснованием (команда и аргументы формируются кодом пакета, shell не используется), в тестах исключён правилом; unused-parameter в тесте.

## Genkit + Google AI Studio · 2026-11-30

- **Поручено:** до этапа 5 настроить Genkit для работы с Google AI Studio (Gemini) по API-ключу.
- **Сделано:**
  - ветка `feat/genkit-googleai` от `main` после мержа PR #4;
  - API Genkit v1.14.0 и плагина `googlegenai` сверено по исходникам в module cache (`GoogleAI{APIKey, BaseURL, HTTPClient}`, поведение `Init` без ключа, `ModelRef`, `genkit.GenerateData`, каталог моделей);
  - `config`: провайдер `googleai`, модель по умолчанию `gemini-3.7-flash`;
  - `internal/llm/genkit`: `New` (один плагин по провайдеру, ключ только из `AI_REVIEW_API_KEY`), `GenerateData[T]`, `Ping`;
  - юнит-тесты на `httptest`-фейке Gemini API; живой smoke-тест под тегом `integration` и цель `make smoke-googleai`.
- **Ключевые решения:** DECISIONS-LOG №40–45.
- **Проверено:** `go test -race ./...` (llm/genkit 89,5 %), `go test -tags integration` (живой тест пропущен без ключа), `golangci-lint run` дал 0 issues. Живой вызов с реальным ключом не выполнялся: ключа в окружении агента нет.

## Этап 5: LLM через Genkit · 2026-12-01

- **Поручено:** `internal/llm/genkit` с одним плагином по `provider`, структурированный вывод с одним ретраем, батчинг по `max_batch_chars`, параллелизм `llm_concurrency`, таймаут на запрос; `internal/llm/prompt` с шаблонами через `embed`, разделителями для данных PR, отдельными блоками правил и находок линтера, `PromptVersion`; тесты на фейковой модели, тест на prompt injection, ручной smoke-тест с реальным ключом.
- **Сделано:**
  - ветка `feat/stage-5-llm` от `main` после мержа PR #5;
  - API плагинов `anthropic`, `compat_oai`, `ollama`, `googlegenai` и `genkit.DefineModelAction` сверено по исходникам Genkit v1.14.0; через skill claude-api уточнены актуальные модели Claude и то, что sampling-параметры для них запрещены;
  - модель по умолчанию выбрана владельцем: `googleai` / `gemini-3.7-flash`; для `anthropic` — `claude-opus-5-5` вместо снятой `claude-sonnet-4-5`;
  - `prompt`: шаблоны, nonce-разделители, `PromptVersion = "v1"`;
  - `genkit`: все четыре провайдера, `Reviewer` (батчи, `errgroup`, ретрай, валидация, учёт токенов, предупреждения);
  - тесты: фейковая модель Genkit (`DefineModelAction`) для логики ревьюера, `httptest`-фейки API для формы запросов каждого провайдера, тесты промпта на prompt injection;
  - локальный запуск `ai-reviewer -event … -diff …`, `diff.SplitPatch`, `testdata/smoke`, цели `make smoke-llm` и `make smoke-local`, README с разделом про smoke-тест.
- **Ключевые решения:** DECISIONS-LOG №46–58.
- **Проверено:** `go test -race ./...` (internal/... 96 %: llm/genkit 93 %, llm/prompt 94 %), `go test -tags integration` (живые тесты пропущены без ключа), `golangci-lint run` дал 0 issues. Smoke с реальным ключом агент не выполнял: ключа в окружении нет.
- **Исправлено после проверки:** Genkit сам отклоняет ответы, не прошедшие схему (enum, лишние поля), — тесты переписаны: такие ответы проверяются как повод для ретрая; gofmt.

## Этап 6: оркестрация и точка входа · 2026-12-01

- **Поручено:** `review.Run` (PR → фильтр → линтер → LLM → отбор → публикация → `$GITHUB_STEP_SUMMARY`), повторный push по `prev..head` через compare API, fail-open, `cmd/ai-reviewer` с `GITHUB_EVENT_PATH`/`GITHUB_TOKEN`/`GITHUB_REPOSITORY`/inputs и graceful shutdown; e2e-тест на фейках всех портов.
- **Сделано:**
  - ветка `feat/stage-6-orchestration` от `main` после мержа PR #6;
  - API go-github (`CompareCommits`, `GetContents`, `ErrorResponse`) сверено через `go doc`;
  - `diff.File.IntersectAdded`; `domain.Comparison`; порт `VCS.CompareCommits`, `review.ErrReviewRejected`;
  - адаптер GitHub: `CompareCommits`, `GetFile` (конфиг из base), 422 → `ErrReviewRejected`;
  - `report`: раздел «Could not be posted inline», флаг `Incomplete` (маркер сохраняет прежний `sha`);
  - `review.Run` + `Result.Markdown()` для step summary;
  - `config.ResolveData`; `cmd`: режим Action (по умолчанию) и локальный (`-event`/`-diff`).
  - Тесты:
    - e2e `review.Run` на фейках VCS/Linter/LLM: полный путь, повторный push, force push, строки из влитой base-ветки, сбои LLM/линтера/GitHub, 422, лимиты, отмена;
    - e2e `main` на `httptest`-фейках GitHub API и Ollama, включая проверку, что токен и ключ не попадают в логи.
- **Ключевые решения:** DECISIONS-LOG №59–69.
- **Проверено:** `go test -race ./...` (internal/... 97 %: review 98 %, vcs/github 94 %, report 100 %; cmd 88 %), `go test -tags integration`, `golangci-lint run` дал 0 issues.
- **Исправлено после проверки:** misspell (`cancelled`), gofmt, gosec G101 на фейковом токене в тесте, лишнее утверждение в тесте.

## Этап 7: упаковка и поставка · 2026-12-01

- **Поручено:**
  - `Dockerfile` (multi-stage, статика, golangci-lint и git, не root);
  - `action.yml` (docker, образ GHCR `:v1`, 8 inputs);
  - `release.yml` (тесты → lint → образ → GHCR → `v1`);
  - `examples/workflow.yml`, `examples/ai-review.yml`;
  - `self-review.yml` (`uses: ./`).
- **Сделано:**
  - ветка `feat/stage-7-packaging` отведена от `feat/stage-6-orchestration`: PR этапа 6 ещё не создан и не вмержен (в `main` вмержен PR #6, это этап 5);
  - версии `docker/*-action` и digest базовых образов сверены с GitHub API и Docker Hub;
  - путь бинаря в образе golangci-lint сверен с `build/buildx-alpine.Dockerfile` тега v2.15.0;
  - проверка назначения PR (метка или `reviewers`) в `cmd`;
  - `main.version`;
  - job `docker` в CI;
  - `.github/ai-review.yml` для самого репозитория.
  - Тесты:
    - `TestEventAssigned`, `TestRunAction_NotAssigned`;
    - `TestActionMetadata`: inputs, отсутствие default, образ;
    - `TestWorkflowsAreValidYAML`: все workflow парсятся, пример соответствует TASK-001;
    - `TestExampleConfig`: пример конфига валиден и совпадает с дефолтами.
- **Ключевые решения:** DECISIONS-LOG №70–80.
- **Проверено:** `go build ./...`, `go test -race ./...`, `golangci-lint run` дал 0 issues.
- **Не проверено локально:**
  - `docker build`: нет Docker daemon, сборку проверит job `docker` в CI;
  - `act`, `gitleaks`: не установлены;
  - actionlint: запуск через `go run` отклонён;
  - Прогон Action на тестовом PR — после мержа и релиза `v1.0.0`.
- **Исправлено после проверки:** в примере конфига стоял `model: ""`, а модель по умолчанию подставляется только при полном разборе. Тест `TestExampleConfig` это поймал: `model` в примере закомментирован, тест идёт через `ResolveData`.

## Этап 8: документация · 2026-12-08

- **Поручено:**
  - README: что делает, быстрый старт, конфигурация, провайдеры, безопасность и ограничения, локальный запуск, разработка;
  - CONTRACTS: inputs и outputs, схема конфига, JSON-схема ответа LLM, маркеры, коды выхода, переменные окружения, гарантии;
  - AI_LOG.
- **Сделано:**
  - ветка `docs/stage-8-documentation` от `main` после мержа PR #8;
  - README переписан полностью:
    - быстрый старт в 3 шага (секрет, workflow, метка);
    - конфигурация: приоритет источников, конфиг из base, `rules` для правил команды, таблица inputs;
    - провайдеры: Gemini, Claude, Qwen через DashScope и OpenRouter, OpenAI-совместимые, Ollama;
    - безопасность и ограничения: что уходит провайдеру, форки, граница доверия, права, prompt injection, лимиты, cgo, UID;
    - локальный запуск, образ, разработка, релиз;
  - CONTRACTS доведён до итогового вида:
    - оглавление и раздел «Гарантии» (fail-open, идемпотентность, один review, права, секреты, граница доверия, объём данных);
    - inputs вместе с секретами, outputs (нет, №81), переменные окружения;
    - формальная JSON-схема ответа LLM;
    - формат inline-комментария, тела review, summary и step summary;
    - пометки «этап N» убраны.
- **Ключевые решения:** DECISIONS-LOG №81–82.
- **Проверено:**
  - утверждения README и CONTRACTS сверены с кодом: дефолты config, иконки и формат комментариев, разделы summary, порядок источников секретов, структура `genkit.Response`;
  - относительные ссылки README ведут на существующие файлы;
  - `go test -race ./...` и `golangci-lint run` зелёные (код не менялся).
- **Не проверено (DoD TASK-001 §6):**
  - демо-PR с меткой `ai-review` в GitHub (нужен секрет `AI_REVIEW_API_KEY` и релиз `v1.0.0` или `self-review.yml`);
  - `gitleaks detect`: не установлен.

### Доработка этапа 8 по замечанию владельца · 2026-12-08

- **Замечание:** по README не получается настроить запуск ревьюера, нужно точнее описать, что, куда и зачем добавлять.
- **Причина:**
  - Тега `v1` в репозитории нет, образа `ghcr.io/maria-bordunova/ai-pr-reviewer:v1` тоже нет (GHCR отвечает 403). Поэтому `uses: Maria-Bordunova/ai-reviewer@v1` не может сработать.
  - В README о необходимости релиза говорилось мимоходом и только в разделе «Development».
- **Сделано:**
  - Быстрый старт переписан для новичка:
    - таблица «что / куда / зачем»;
    - предусловия (выпущенный `v1` и публичный образ, Actions включены, PR не из форка);
    - шаги: секрет, workflow, метка, проверка, конфиг. У каждого шага есть «зачем»;
    - построчные пояснения к workflow;
    - что увидеть после прогона и где искать лог.
  - Добавлены:
    - таблица «Troubleshooting» с текстами реальных ошибок и сообщений ревьюера;
    - раздел «Publishing a release» для мейнтейнера: тег, workflow release, публичный пакет GHCR, проверка, как попробовать без релиза через `self-review.yml`.
  - Тексты сообщений в таблице сверены с кодом (`golangci.go`, `action.go`, `genkit/client.go`).
- **Проверки инструментами после их установки:**
  - `gitleaks git` (56 коммитов) и `gitleaks dir`: no leaks found;
  - `docker build`: проходит, образ 506 МБ;
  - smoke-тест образа: проходит;
  - golangci-lint в контейнере под UID 1001 на read-only workspace другого владельца: отработал.

### Руководство «от нуля до первого запуска» · 2026-12-08

- **Поручено:** профессиональная документация, которая шаг за шагом ведёт от нуля до первого запуска.
- **Сделано:** `docs/GETTING-STARTED.md`:
  - как это работает и кто что делает;
  - часть А — публикация `v1` мейнтейнером: проверка, тег, release, публичный пакет GHCR;
  - часть Б — подключение:
    - требования;
    - ключ Gemini;
    - секрет;
    - настройки Actions;
    - workflow с таблицей «фрагмент / смысл / что будет без него»;
    - метка;
    - конфиг и другие провайдеры;
  - часть В — первый запуск на тестовом PR, где смотреть результат, повторный push;
  - часть Г — диагностика по этапу, на котором всё остановилось: прогон не появился, пропущен, красный, зелёный без комментариев;
  - часть Д — что дальше;
  - словарь.

  На руководство ссылаются README, CONTRACTS и `examples/workflow.yml`. Решение №83.
- **Проверено:**
  - тестовый файл из руководства прогнан через golangci-lint 2.15.0 с настройками по умолчанию: 2 замечания `errcheck`, как написано;
  - тексты сообщений сверены с кодом;
  - все относительные ссылки и якоря проверены скриптом.
- **Не проверено:** пути в интерфейсе GitHub сверены по памяти, а не на живом репозитории. Подтвердятся при демо-прогоне.

### Единое имя `ai-reviewer` · 2026-12-08

- **Замечание владельца:** неконсистентность. Репозиторий называется `ai-reviewer`, а образ — `ai-pr-reviewer`.
- **Сделано:**
  - образ переименован в `ghcr.io/maria-bordunova/ai-reviewer` в `action.yml`, `release.yml`, `ci.yml`, `Makefile`, тесте `TestActionMetadata`, README, CONTRACTS и GETTING-STARTED;
  - User-Agent клиента GitHub теперь `ai-reviewer`;
  - решение №84.
- **Проверено:**
  - `grep` не находит `ai-pr-reviewer` вне TASK-001 и исторических записей;
  - тесты, lint и `docker build` зелёные.
