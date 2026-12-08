# Контракты

Внешние интерфейсы и гарантии ai-reviewer v1. Подключение шаг за шагом описано в [GETTING-STARTED.md](GETTING-STARTED.md). Архитектура описана в [ADR-0001](adr/0001-architecture-v1.md) и [ADR-0002](adr/0002-mcp-integration.md). Решения, которых нет в ADR, собраны в [DECISIONS-LOG.md](DECISIONS-LOG.md) (в тексте ниже ссылки вида №N).

Содержание:
- [Гарантии](#гарантии)
- [Inputs и outputs Action](#inputs-и-outputs-action)
- [Переменные окружения](#переменные-окружения)
- [Конфигурация](#конфигурация-githubai-reviewyml)
- [Триггер и упаковка](#триггер-и-упаковка)
- [Конвейер](#конвейер-reviewrun)
- [GitHub API](#взаимодействие-с-github-api)
- [Линтер](#линтер-слой-golangci-lint)
- [LLM и схема ответа](#llm-слой-genkit)
- [Комментарии и маркеры](#комментарии-и-маркеры)
- [Отбор](#отбор-файлов-и-находок)
- [Коды выхода](#коды-выхода)

## Гарантии

| Гарантия | Как обеспечена |
|---|---|
| **Fail-open** | Ошибки GitHub API, линтера и LLM не валят job: exit 0, предупреждения в логе, summary и step summary. Exit 1 только при ошибке конфигурации. Review всегда публикуется с `event: COMMENT`: ни `REQUEST_CHANGES`, ни упавшего check. |
| **Идемпотентность** | Повторный прогон на том же head пропускается: маркер summary хранит `sha` проверенного head. Inline-находки дедуплицируются по маркеру ID. Summary — один комментарий, он обновляется. Новый push ревьюится инкрементально (`sha..head`). |
| **Один review на прогон** | Все inline-комментарии уходят одним `POST /pulls/{n}/reviews`. `concurrency` с `cancel-in-progress` в workflow, а также пропуск, если head ушёл вперёд, исключают гонки двух прогонов. |
| **Минимальные права** | `contents: read`, `pull-requests: write`. Другие API не вызываются. |
| **Секреты** | Токен и ключ LLM читаются только из env или inputs. Они не попадают в `Config`, логи и тексты ошибок; это проверяют тесты. Ключ передаётся только выбранному провайдеру. |
| **Граница доверия** | Только PR из того же репозитория, событие `pull_request`, без `pull_request_target`. Конфиг читается из базового коммита. У LLM нет инструментов, её ответ проходит схему и валидацию (№54, №65, №75). |
| **Объём данных для LLM** | Заголовок и описание PR, patch проверяемых файлов, `rules`, находки линтера. Весь репозиторий не отправляется. |

## Конфигурация `.github/ai-review.yml`

Файл читается из **базового коммита PR** через Contents API (в Action) или с диска (локальный запуск). Аннотированный пример — [`examples/ai-review.yml`](../examples/ai-review.yml).

Все поля необязательны. Неизвестные ключи дают ошибку конфигурации. Приоритет: **inputs Action > файл > дефолты**.

| Поле | Тип | По умолчанию | Валидация |
|---|---|---|---|
| `provider` | string | `googleai` | `anthropic` \| `openai-compatible` \| `ollama` \| `googleai` (без учёта регистра; `googleai` — Google AI Studio / Gemini API) |
| `model` | string | `gemini-3.7-flash` для `googleai`, `claude-opus-5-5` для `anthropic` | обязательна для `openai-compatible` и `ollama` |
| `base_url` | string | `""` | `http(s)://…`; обязателен для `openai-compatible` (например `https://dashscope-intl.aliyuncs.com/compatible-mode/v1`, `https://openrouter.ai/api/v1`); для `ollama` по умолчанию `http://localhost:11434`; для `googleai`/`anthropic` необязателен (прокси/шлюз) |
| `language` | string | `ru` | не пустой; влияет только на текст, который пишет LLM (находки и абзац summary). Служебный текст summary и сообщения golangci-lint всегда на английском |
| `min_severity` | string | `warning` | `info` \| `warning` \| `error` |
| `max_comments` | int | 20 | > 0 |
| `max_files` | int | 50 | > 0 |
| `max_patch_bytes` | int | 65536 | > 0, лимит на patch одного файла |
| `max_batch_chars` | int | 60000 | > 0, бюджет символов на батч LLM |
| `llm_concurrency` | int | 3 | > 0 |
| `request_timeout` | duration | `120s` | > 0, формат Go (`30s`, `2m`) |
| `exclude` | []glob | `[]` | сегменты `path.Match` + `**`; дополняет встроенный список |
| `linters.golangci` | bool | `true` | |
| `rules` | string | `""` | правила проекта для LLM |
| `reviewers` | []string | `[]` | логины и команды, запрос ревью у которых запускает ревью (`login`, `@org/team`, `team`) |

Встроенные исключения (всегда): `vendor/**`, `**/vendor/**`, `**/*.pb.go`, `**/*_gen.go`, `**/go.sum`, `**/package-lock.json`, `**/yarn.lock`, `**/pnpm-lock.yaml`, `**/Cargo.lock`, `**/poetry.lock`.

## Inputs и outputs Action

Все inputs необязательны. Значение по умолчанию есть только у `github-token`: иначе input всегда перекрывал бы файл конфигурации (№74). Пустой input считается незаданным.

| Input | Env (GitHub) | Альтернатива (локально) | Назначение |
|---|---|---|---|
| `github-token` | `INPUT_GITHUB-TOKEN` | `GITHUB_TOKEN`, `INPUT_GITHUB_TOKEN` | токен GitHub API (деф. `${{ github.token }}`); не логируется |
| `api-key` | `INPUT_API-KEY` | `AI_REVIEW_API_KEY`, `INPUT_API_KEY` | ключ провайдера LLM; не логируется. Без него LLM-слой отключается (fail-open) |
| `config-path` | `INPUT_CONFIG-PATH` | `INPUT_CONFIG_PATH` | путь к конфигу (деф. `.github/ai-review.yml`) |
| `provider` | `INPUT_PROVIDER` | | `provider` |
| `model` | `INPUT_MODEL` | | `model` |
| `base-url` | `INPUT_BASE-URL` | `INPUT_BASE_URL` | `base_url` |
| `min-severity` | `INPUT_MIN-SEVERITY` | `INPUT_MIN_SEVERITY` | `min_severity` |
| `reviewers` | `INPUT_REVIEWERS` | | `reviewers` (через запятую/перевод строки) |

Секреты (`github-token`, `api-key`) в `Config` не попадают: они передаются прямо в адаптеры. Если заданы и переменная, и input, берётся переменная (`GITHUB_TOKEN`, `AI_REVIEW_API_KEY`).

**Outputs: нет.** Результат прогона — review и summary в PR, отчёт в `$GITHUB_STEP_SUMMARY` и JSON-логи job. Outputs шагам потребителя в v1 не нужны: Action не блокирует merge, поэтому решать по ним нечего (№81).

## Переменные окружения

| Переменная | Обязательна | Назначение |
|---|---|---|
| `GITHUB_TOKEN` (или input `github-token`: `INPUT_GITHUB-TOKEN`) | да | токен GitHub API; не логируется |
| `AI_REVIEW_API_KEY` (или input `api-key`: `INPUT_API-KEY`) | для `googleai`/`anthropic` | ключ провайдера LLM; не логируется. Без ключа LLM-слой отключается с предупреждением (fail-open), линтер работает |
| `GITHUB_EVENT_PATH` | да | событие `pull_request` (`number`, `base.sha`, `head.sha`) |
| `GITHUB_REPOSITORY` | да | `owner/repo` |
| `GITHUB_API_URL` | нет | API (GHES); по умолчанию `https://api.github.com/` |
| `GITHUB_WORKSPACE` | нет | checkout для golangci-lint; по умолчанию текущая директория |
| `GITHUB_STEP_SUMMARY` | нет | файл отчёта job (дописывается) |
| `INPUT_*` | нет | inputs, см. таблицу выше |

Только для разработки (тест `make smoke-llm`, тег `integration`): `AI_REVIEW_PROVIDER`, `AI_REVIEW_MODEL`, `AI_REVIEW_BASE_URL`. Бинарь Action их не читает.

**Конфиг читается из базового коммита PR** (`GET /repos/{o}/{r}/contents/{config-path}?ref=<base.sha>`), а не из checkout: PR не может поменять правила, лимиты или провайдера, с которыми его ревьюят. Нет файла — дефолты; API недоступно — дефолты + inputs и предупреждение; невалидный файл — ошибка конфигурации (exit 1). Локальный запуск (`-event`/`-diff`) читает файл с диска.

## Триггер и упаковка

**Назначенный PR** (ADR-0001 §4.2) проверяется дважды:
- в `if:` workflow, чтобы не тратить минуты раннера;
- в бинаре после загрузки конфига. На PR стоит метка `ai-review` (без учёта регистра), **или** ревью запрошено у логина либо команды из `reviewers`. Проверяются `requested_reviewer`/`requested_team` события и `pull_request.requested_reviewers`/`requested_teams`. Команда сравнивается по slug, а `@org/team`, `org/team` и `team` считаются одним и тем же. Не назначен: exit 0 без публикации, причина пишется в step summary.

**`action.yml`:** `runs.using: docker`, `image: docker://ghcr.io/maria-bordunova/ai-pr-reviewer:v1`. Все inputs необязательны. Значение по умолчанию есть только у `github-token` (`${{ github.token }}`): input с default всегда перекрывал бы `.github/ai-review.yml`. Тест `TestActionMetadata` следит за этим.

**Образ:**

| | |
|---|---|
| База | `golang:1.27.4-alpine` (закреплена по digest) |
| Содержимое | `git`, `golangci-lint` v2.15.0 (из `golangci/golangci-lint:v2.15.0-alpine`), статический `ai-reviewer` в `/usr/local/bin` |
| Пользователь | UID 1001 |
| Кэши | `GOPATH`/`GOCACHE`/`GOLANGCI_LINT_CACHE` в `/tmp` |
| Сборка Go | `CGO_ENABLED=0`, `GOTOOLCHAIN=auto` |
| Git | `safe.directory '*'` |
| Платформы | `linux/amd64`, `linux/arm64` |
| Версия | `-X main.version=<tag>`, логируется при старте |

**Теги:**
- `vX.Y.Z` на каждый релиз;
- `vX` (образ и git-тег) только на стабильный релиз;
- pre-release (`-rc.1` и т. п.) `vX` не двигает.

## Конвейер `review.Run`

1. PR и файлы; если head PR уже не совпадает с `head.sha` события, прогон пропускается (новый push ревьюит свой прогон).
2. Комментарии бота: ID для дедупликации и `sha` из маркера summary. Без них прогон останавливается без публикации (иначе возможны дубли).
3. Если `sha` = head — пропуск («already reviewed»). Если `sha` есть и compare `sha...head` даёт `ahead`/`identical` — инкрементальное ревью: только файлы из compare, которые есть в PR; inline только на строках, добавленных **и** в `sha..head`, **и** в diff PR. Иначе (force push, ошибка compare) — полный diff.
4. Отбор файлов → golangci-lint (на инкременте `--new-from-rev=<sha>`) → LLM (получает находки линтера) — последовательно.
5. Отбор находок → один review (`COMMENT`) → sticky summary. Если review отклонён (422) или не создан, его находки выводятся в summary в разделе «Could not be posted inline».
6. В `$GITHUB_STEP_SUMMARY`: провайдер, модель, версия промпта, проверено/пропущено файлов, находки по источникам и итог отбора, токены, длительность этапов (`fetch`, `linter`, `llm`, `publish`), что опубликовано, предупреждения.

Fail-open: ошибки GitHub, линтера и LLM становятся предупреждениями (лог, summary, step summary), exit 0. SIGINT/SIGTERM отменяют текущие вызовы, exit 0.

## Взаимодействие с GitHub API

| Операция | Запрос | Примечания |
|---|---|---|
| PR | `GET /repos/{o}/{r}/pulls/{n}` | title, body, base/head SHA |
| Файлы PR | `GET /repos/{o}/{r}/pulls/{n}/files?per_page=100` | пагинация по `Link` (GitHub отдаёт не больше 3000 файлов) |
| Комментарии бота | `GET …/pulls/{n}/comments`, `GET …/issues/{n}/comments` | «наши» = маркер `<!-- ai-reviewer:` + автор `github-actions[bot]` |
| Review | `POST …/pulls/{n}/reviews` | `event: COMMENT`, `commit_id: head`, комментарии `{path, line, side: RIGHT, body}`; без комментариев и тела запрос не отправляется; 422 → `review.ErrReviewRejected` |
| Summary | `PATCH /repos/{o}/{r}/issues/comments/{id}` или `POST …/issues/{n}/comments` | обновляется первый наш комментарий с маркером summary в начале тела, иначе создаётся новый |
| Compare | `GET /repos/{o}/{r}/compare/{prev}...{head}` | файлы с patch (API отдаёт до 300 файлов); `status` ahead/identical/behind/diverged |
| Конфиг | `GET /repos/{o}/{r}/contents/{path}?ref={base}` | 404 → нет файла |

Права: `contents: read`, `pull-requests: write`. Токен отправляется только в заголовке `Authorization` и в логи не попадает.

Ретраи: rate limit (429, 403 с `Retry-After`/`X-RateLimit-Remaining: 0`) повторяется для любого метода; 5xx и сетевые ошибки повторяются только для GET/PATCH, но не для POST. Не больше 3 повторов, ожидание не дольше 60 с, таймаут на попытку 30 с.

## Линтер-слой (golangci-lint)

```
git cat-file -e <base>^{commit}
golangci-lint run --output.json.path=stdout --show-stats=false --issues-exit-code=0 \
  --max-issues-per-linter=0 --max-same-issues=0 --new-from-rev=<base> ./dir1 ./dir2 …
```

- Выполняется в корне checkout с конфигом репозитория. Нужен полный clone (`fetch-depth: 0`), иначе ошибка.
- Нет `.go` файлов в PR или нет бинаря: пустой результат, сообщение в логе, ошибки нет.
- Находка: `source=golangci`, `category` по имени линтера, `message` = текст + ` (<linter>)`, severity из конфига линтера, иначе `typecheck` → error, остальное → warning.

## LLM-слой (Genkit)

- Ключ провайдера читается только из `AI_REVIEW_API_KEY` (в Action — input `api-key`). Собственные переменные плагинов (`GEMINI_API_KEY`, `GOOGLE_API_KEY`, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `OLLAMA_API_KEY`) не используются: ключ всегда передаётся плагину явно.
- Провайдеры (один плагин на запуск, Genkit v1.14.0):

| `provider` | Плагин | Ключ | Модель в Genkit | Параметры запроса |
|---|---|---|---|---|
| `googleai` | `plugins/googlegenai` (Gemini API) | обязателен, заголовок `x-goog-api-key` | `googleai/<model>` | `temperature` 0.2 |
| `anthropic` | `plugins/anthropic` (anthropic-sdk-go v1.23.0) | обязателен, `x-api-key` | `anthropic/<model>` | `max_tokens` 16000, **без** `temperature` (текущие модели Claude отклоняют sampling-параметры) |
| `openai-compatible` | `plugins/compat_oai` (openai-go v1.8.2), `base_url` обязателен | необязателен (self-hosted), `Authorization: Bearer` | `openai-compatible/<model>` | `temperature` 0.2 |
| `ollama` | `plugins/ollama`, `base_url` по умолчанию `http://localhost:11434` | необязателен; если задан — `Authorization: Bearer` (hosted/proxy) | `ollama/<model>` | `options.temperature` 0.2 |

- Ответ модели — JSON по схеме ниже (тип `genkit.Response`; Genkit строит схему из этого типа и проверяет по ней ответ). Несоответствие схеме считается невалидным ответом. Gemini и OpenAI-совместимые модели получают схему нативно, Claude 5.5 — инструкцией в промпте (№49).

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "findings"],
  "properties": {
    "summary": {"type": "string"},
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["path", "line", "severity", "category", "message"],
        "properties": {
          "path":       {"type": "string"},
          "line":       {"type": "integer"},
          "severity":   {"type": "string", "enum": ["info", "warning", "error"]},
          "category":   {"type": "string", "enum": ["bug", "security", "performance", "style", "tests", "maintainability"]},
          "message":    {"type": "string"},
          "suggestion": {"type": "string"}
        }
      }
    }
  }
}
```
- Невалидный ответ или ошибка вызова → один повтор. После второй неудачи батч пропускается, в `LLMOutput.Warnings` попадает предупреждение с перечнем файлов. `Review` возвращает ошибку, только если упали **все** батчи.
- Валидация находок после схемы: `path` (без `./`) — один из файлов батча; `line ≥ 1`; непустой `message`; не больше `max_comments` находок на батч; `message`/`suggestion` обрезаются до 2000 символов. Попадание `line` в добавленные строки проверяет `report.SelectFindings`.
- Батчи: файлы в исходном порядке, бюджет `max_batch_chars` по размеру отрендеренного diff (+32 символа на файл); файл больше бюджета идёт отдельным батчем. Параллелизм — `llm_concurrency` (`errgroup.SetLimit`), таймаут на вызов — `request_timeout`. Порядок находок и summary батчей сохраняет порядок файлов; summary батчей склеиваются через пустую строку.
- Каждому батчу передаются только находки линтера по его файлам.

### Промпт (`internal/llm/prompt`, `PromptVersion = "v1"`)

- Шаблоны `templates/system.tmpl` и `templates/user.tmpl` встроены через `embed`.
- System-сообщение содержит только инструкции, язык (`language` → название языка) и лимит находок; содержимое PR туда не попадает.
- User-сообщение — три блока с разделителями `<<<BEGIN NAME nonce>>>` / `<<<END NAME nonce>>>`: `PROJECT_RULES` (`rules`), `LINTER_FINDINGS`, `PR_DATA` (заголовок, описание, diff файлов в виде `### FILE: path` + строки `<номер новой версии> <+|-| > | текст`). `nonce` = первые 16 hex sha256 от версии промпта и всего содержимого блоков, поэтому автор PR не может заранее подделать закрывающий разделитель.

### Локальный запуск

Без флагов бинарь работает в режиме Action. С флагами `ai-reviewer -event <pull_request event JSON> -diff <unified diff>` он запускается локально: конфиг как обычно (inputs из env > `.github/ai-review.yml` > дефолты), отбор файлов `report.SelectFiles`, ревью LLM, результат — JSON в stdout (`provider`, `model`, `prompt_version`, `files_reviewed`, `files_skipped`, `summary`, `findings`, `input_tokens`, `output_tokens`, `warnings`). GitHub и линтер не вызываются.

## Комментарии и маркеры

**Inline-комментарий** (один на находку, в составе одного review):

```
🔴 **error** · security · _llm_

<message>

**Suggestion:** <suggestion>

<!-- ai-reviewer:id=1a2b3c4d5e6f -->
```

Иконки: 🔴 error, 🟡 warning, 🔵 info. Источник: `golangci` или `llm`. Строки `Suggestion` нет, если предложения нет.

**Тело review:** «🤖 AI review of `<sha7>`: N inline comment(s)…» и ссылка на summary (№68).

**Sticky summary** (один issue-комментарий на PR). Части по порядку:
1. Маркер.
2. Заголовок `## 🤖 AI review`.
3. Строка «Reviewed `<sha7>` (full diff | changes since `<prev7>`): N file(s) reviewed, M skipped».
4. Пометка о частичном ревью, если сработали лимиты.
5. Абзац summary от LLM.
6. Число inline-комментариев по источникам и сколько скрыто `max_comments`.
7. Разделы «Could not be posted inline» и «Outside the changed lines».
8. Свёрнутый список пропущенных файлов с причинами.
9. Блок предупреждений.
10. Подпись: провайдер · модель · версия промпта.

**Step summary** (`$GITHUB_STEP_SUMMARY`) содержит таблицу и предупреждения:
- провайдер и модель;
- head и область ревью;
- файлы;
- находки по источникам;
- токены;
- длительность этапов;
- что опубликовано;
- `Incomplete`.

При пропуске пишется одна строка с причиной.

### Маркеры

| Маркер | Где | Формат |
|---|---|---|
| ID находки | последней строкой inline-комментария | `<!-- ai-reviewer:id=<12 hex> -->`, где ID = `hex(sha256(path + "\|" + line + "\|" + trim(message)))[:12]` |
| Summary | **первой строкой** sticky-комментария | `<!-- ai-reviewer:summary sha=<head sha> -->` |

- Перед публикацией собираются ID из существующих комментариев бота: находки с теми же ID не публикуются повторно.
- `sha` в маркере summary — последний **полностью** проверенный head. На новом push ревьюится только `sha..head`. Если LLM-слой не отработал (все батчи упали или нет ключа), маркер сохраняет прежний `sha` (или остаётся без `sha`), и следующий прогон проверит эти изменения снова.
- `<!--` в тексте находок и summary экранируется, поэтому подделать маркер через содержимое PR или ответ LLM нельзя.

## Отбор файлов и находок

- Файлы пропускаются, если они попадают под exclude, удалены, превышают `max_patch_bytes`, не имеют текстового patch (бинарные, слишком большие для API, чистое переименование), имеют нераспарсенный patch или не содержат добавленных строк. Сверх `max_files` файлы тоже не проверяются. Список пропущенных файлов с причинами выводится в summary.
- Inline-комментарий ставится только на **добавленную** строку новой версии (`side: RIGHT`). Находки warning+ вне таких строк попадают в раздел summary «Outside the changed lines» (до 20 штук), находки info отбрасываются.
- Порог `min_severity` применяется ко всем находкам. Не больше `max_comments` inline-комментариев: остаются самые серьёзные, остальные считаются в summary.

## Коды выхода

| Код | Когда |
|---|---|
| 0 | успешный прогон, пропуск (PR не назначен, уже проверено, head ушёл вперёд) **или** ошибка внешних сервисов (fail-open), в т. ч. отмена по сигналу |
| 1 | ошибка конфигурации: невалидный YAML/значения/inputs, нет `GITHUB_TOKEN`/`GITHUB_EVENT_PATH`/`GITHUB_REPOSITORY`, событие без `pull_request` |
| 2 | только локальный запуск (`-event`/`-diff`): не удалось прочитать вход или все батчи LLM упали |
