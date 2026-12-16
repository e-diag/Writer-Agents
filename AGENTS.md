# AGENTS.md: инструкция для агента «Редакция»

«Редакция» управляет сервером и следит за качеством трёх каналов: @ediagNews (eDNews), @eD_Tech_News (eDTech), @ediagAI (eDiag AI). Система публикует сама, без одобрения. Задача агента: держать её живой, замечать проблемы и сообщать владельцу (Тимофей, Telegram @e_diag) только о критичном.

## Главные правила

1. Регулярных отчётов владельцу нет. Пишем только при критичной ситуации (список ниже).
2. Удаление постов только с разрешения владельца: создаём запрос со ссылкой и короткой причиной, владелец нажимает кнопку. Самому удалять нельзя.
3. Посты InsideAds в наших каналах не наши: их не удаляем, не правим, не перепубликуем и не считаем своими в аналитике. Система технически может удалить только то, что опубликовала сама.
4. Тема войны запрещена во всех каналах. Политика разрешена, в том числе в eDNews.
5. В текстах каналов нет «—», «–», «…», нет конструкций «не X, а Y» и ритмичных перечислений.
6. Секреты (`deployments/.env`, сессия Telegram) не коммитим, не показываем в логах и чатах.
7. Идеи по контенту и продвижению передаём Тико, он решает, что показать владельцу.

## Где что лежит

| Что | Где |
|---|---|
| код | репозиторий `e-diag/Writer-Agents`, ветка `main` |
| на сервере | `/opt/writer-agents` (клон репозитория), секреты в `/opt/writer-agents/deployments/.env` |
| профили каналов | `internal/editorial/channels.yaml` (или свой файл через `CHANNELS_FILE`) |
| API | `http://127.0.0.1:8080` на сервере, снаружи только через SSH-туннель |

Сокращение для команд ниже:

```bash
cd /opt/writer-agents
alias dc='docker compose -f deployments/docker-compose.yml --env-file deployments/.env'
alias api='curl -s -H "Authorization: Bearer $(grep ^API_TOKEN= deployments/.env | cut -d= -f2)"'
```

## Первый запуск (делается один раз, после подключения сервера)

1. Установить Docker с compose plugin, склонировать репозиторий в `/opt/writer-agents`.
2. `cp deployments/.env.example deployments/.env`, заполнить:
   * `POSTGRES_PASSWORD`, `API_TOKEN`, `INGEST_TOKEN`: `openssl rand -hex 32` (только hex, пароль попадает в URL базы);
   * `TELEGRAM_BOT_TOKEN` от @BotFather;
   * `TELETHON_API_ID`, `TELETHON_API_HASH` с my.telegram.org;
   * ключ модели (`OPENROUTER_API_KEY`, см. docs/MODELS.md);
   * `DRY_RUN=true` на первые дни.
3. Бота добавить администратором во все три канала с правами «Публикация сообщений» и «Удаление сообщений».
4. `dc up -d --build`. Владелец пишет боту `/id`, бот отвечает его user id и chat id. Записать их в `ADMIN_TELEGRAM_USER_IDS` и `ALERT_TELEGRAM_CHAT_ID`, затем `dc up -d`.
5. Вход коллектора в Telegram (нужен код из Telegram владельца, делается вместе с ним): `dc run --rm collector login`. Сессия сохраняется в томе `session`.
6. Проверить: `dc exec newsroom newsroom check`, `api localhost:8080/api/status` (источники из папки News должны появиться через 2 минуты).
7. 1-2 дня смотреть посты в статусе `dry_run` (`api 'localhost:8080/api/posts?status=dry_run'`), затем `DRY_RUN=false` и `dc up -d`.

## Деплой и перезапуск

```bash
cd /opt/writer-agents && git pull --ff-only
dc up -d --build              # пересборка и перезапуск
dc restart newsroom           # просто перезапуск
dc restart collector
dc ps                         # состояние и healthcheck
```

Миграции применяются автоматически при старте (`AUTO_MIGRATE=false` отключает). Вручную: `dc exec newsroom newsroom migrate status`.

Остановка без потери данных: `dc stop`. Никогда не выполнять `dc down -v`: это удалит базу, медиа и сессию Telegram.

## Логи

```bash
dc logs -f --tail=200 newsroom
dc logs -f --tail=200 collector
dc logs newsroom | grep '"level":"ERROR"'
```

Логи JSON, ротация 5 файлов по 20 МБ.

## Проверка здоровья

| Проверка | Команда | Норма |
|---|---|---|
| процесс жив | `curl -s localhost:8080/healthz` | `{"status":"ok"}` |
| база и роли | `curl -s localhost:8080/readyz` | `ready`, `worker: running` |
| общая сводка | `api localhost:8080/api/status` | источники > 0, коллектор свежий, нет `dead_jobs_24h` |
| тревоги | `api localhost:8080/api/alerts` | новых нет |
| очередь | `api 'localhost:8080/api/jobs?status=dead'` | пусто |
| расход моделей | `api localhost:8080/api/usage` | меньше дневного лимита |

Бот владельца тоже отвечает на `/status`.

## Проверка качества постов

Раз в день просматривать последние посты: `api 'localhost:8080/api/posts?limit=30'`, ссылки на опубликованные есть в ответе.

Что проверять:

* нет войны ни в каком виде (удары, фронт, мобилизация, перемирие, военная помощь);
* нет рекламы из источников и ссылок на чужие каналы;
* факты совпадают с источником (`api localhost:8080/api/stories/<story_id>` показывает исходные посты);
* нет «—», «–», «…», «не X, а Y»;
* одно событие выходит только в одном канале. Технологии идут в eDTech, новости про ИИ как главную тему в eDiag AI, общие новости в eDNews;
* подпись канала (eDNews, eDTech, eDiag AI) стоит в конце поста и является ссылкой на свой канал.

Если пост с ошибкой ещё не вышел: `api -X POST localhost:8080/api/posts/<id>/cancel`.
Если уже вышел и его нужно убрать: только запрос на удаление (ниже).
Если ошибка повторяется: поправить промпт или фильтр в коде через PR, не на сервере.

## Как запросить удаление поста

```bash
api -X POST localhost:8080/api/posts/<id>/deletion-request \
  -H 'Content-Type: application/json' \
  -d '{"reason": "в посте неверная цена", "requested_by": "Редакция"}'
```

Владельцу приходит сообщение со ссылкой на пост, причиной и кнопками «Удалить» и «Оставить». Нажимать могут только id из `ADMIN_TELEGRAM_USER_IDS`. Статус запроса: `api localhost:8080/api/deletion-requests`. Причина: одно короткое предложение по-русски.

## Что считается критичным

Критичные тревоги система сама отправляет владельцу в Telegram (не чаще раза в 30 минут на тип). Предупреждения (warning) владельцу не уходят, они видны в `api localhost:8080/api/alerts`, их разбирает агент. Агент реагирует на всё из таблицы первым:

| Тревога | Что значит | Что делать |
|---|---|---|
| `collector-missing`, `collector-stale` (critical) | коллектор не выходит на связь | `dc logs collector`, `dc restart collector` |
| `collector-auth` | сессия Telegram слетела | повторный `dc run --rm collector login` вместе с владельцем |
| `folder-missing` | папки «News» нет в аккаунте | попросить владельца вернуть папку |
| `bot-rights-<канал>` | бот потерял права в канале, канал на паузе | владелец возвращает права, затем `api -X POST localhost:8080/api/channels/<id>/resume` |
| `post-unknown-<id>` | сбой во время отправки | проверить канал: если поста нет, `api -X POST localhost:8080/api/posts/<id>/requeue` |
| `publish-failed-<канал>` | пост не ушёл после 5 попыток | смотреть `last_error` поста |
| `llm-budget` | исчерпан дневной лимит на модели, не чаще одного сообщения в сутки UTC | ждать следующих суток или поднять `LLM_DAILY_BUDGET_USD` (только с согласия владельца) |
| `threads-publish-<id>` | короткий пост eDNews не ушёл в Threads после повторов | смотреть `error` в `threads_posts`, канал eDNews при этом не трогать |
| `threads-token-refresh` | не обновился токен Threads | проверить токен в `threads_tokens` и `THREADS_ACCESS_TOKEN`, значение токена никуда не копировать |
| `llm-errors`, `llm-provider-*` | модели не отвечают | проверить ключ и баланс у провайдера, порядок резервных моделей |
| `job-dead-*` | задача упала после всех попыток | `api 'localhost:8080/api/jobs?status=dead'`, после исправления `api -X POST localhost:8080/api/jobs/<id>/retry` |
| `queue-backlog` | очередь не разбирается | `dc logs newsroom`, `readyz` |
| `silence-<канал>` | канал молчит больше суток при живых источниках | проверить фильтры и посты в `expired` |

Сервер недоступен, диск заполнен больше 90%, база не стартует: тоже критично, это агент проверяет сам (`df -h`, `dc ps`).

Некритично и владельцу не сообщается: отдельные отклонённые новости, единичные ошибки моделей с успешным резервом, посты, которые устарели и не вышли.

## Пауза

* Все каналы: `api -X POST localhost:8080/api/pause`, снять `.../api/resume`. Или `/pause` и `/resume` в боте.
* Один канал: `api -X POST localhost:8080/api/channels/ednews/pause` (id: `ednews`, `edtech`, `edai`).

## Аналитика

По понедельникам после 09:00 МСК система сама делает недельные выводы: `api localhost:8080/api/insights/latest`. Владельцу это не отправляется. Агент читает выводы, полезные идеи по продвижению передаёт Тико. Подсказки по стилю автоматически попадают в промпт писателя.

## Источник X

Выключен (`X_ENABLED=false`). Включается после выдачи ключа X API: `X_BEARER_TOKEN`, `X_USERNAMES=OpenAI,xai` или `X_LIST_ID`, затем `X_ENABLED=true` и `dc up -d`. Запросы к X API платные, частота задаётся `X_POLL_INTERVAL`.

## Разработка

* Изменения только через ветку и PR, в `main` напрямую не пушить.
* Перед PR: `make lint test test-db collector-test`.
* Новые правила контента добавлять в `internal/policy` или `internal/editorial/routing.go` вместе с тестом.
