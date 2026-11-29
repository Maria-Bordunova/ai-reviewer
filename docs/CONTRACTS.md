# Контракты

> Документ дополняется по этапам. Здесь зафиксировано то, что уже реализовано.

## Конфигурация `.github/ai-review.yml`

Все поля необязательны. Неизвестные ключи дают ошибку конфигурации. Приоритет: **inputs Action > файл > дефолты**.

| Поле | Тип | По умолчанию | Валидация |
|---|---|---|---|
| `provider` | string | `anthropic` | `anthropic` \| `openai-compatible` \| `ollama` (без учёта регистра) |
| `model` | string | `claude-sonnet-4-5` только для `anthropic` | обязательна для остальных провайдеров |
| `base_url` | string | `""` | `http(s)://…`; обязателен для `openai-compatible` |
| `language` | string | `ru` | не пустой |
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
| `reviewers` | []string | `[]` | логины/команды для триггера `review_requested` |

Встроенные исключения (всегда): `vendor/**`, `**/vendor/**`, `**/*.pb.go`, `**/*_gen.go`, `**/go.sum`, `**/package-lock.json`, `**/yarn.lock`, `**/pnpm-lock.yaml`, `**/Cargo.lock`, `**/poetry.lock`.

## Inputs Action → переменные окружения

| Input | Env (GitHub) | Альтернатива (локально) | Переопределяет |
|---|---|---|---|
| `config-path` | `INPUT_CONFIG-PATH` | `INPUT_CONFIG_PATH` | путь к конфигу (деф. `.github/ai-review.yml`) |
| `provider` | `INPUT_PROVIDER` | | `provider` |
| `model` | `INPUT_MODEL` | | `model` |
| `base-url` | `INPUT_BASE-URL` | `INPUT_BASE_URL` | `base_url` |
| `min-severity` | `INPUT_MIN-SEVERITY` | `INPUT_MIN_SEVERITY` | `min_severity` |
| `reviewers` | `INPUT_REVIEWERS` | | `reviewers` (через запятую/перевод строки) |

Секреты (`github-token`, `api-key`) в `Config` не попадают и обрабатываются адаптерами (этапы 3 и 5).

## Коды выхода

| Код | Когда |
|---|---|
| 0 | успешный прогон **или** ошибка внешних сервисов (fail-open) |
| 1 | ошибка конфигурации (невалидный YAML, значения, inputs) |
