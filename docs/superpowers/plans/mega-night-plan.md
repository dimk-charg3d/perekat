# Мега-ночной план: живой аудит и волны работ

- **Дата аудита:** 2026-12-20
- **Репозиторий:** `github.com/charg3d/perekat`
- **Ветка:** `design/platform-expansion`, HEAD `564add6`
- **Режим:** только чтение; этот документ — единственная запись.
- **Источники:** код на HEAD, `docs/superpowers/specs/2026-12-10-platform-expansion-design.md`, `docs/superpowers/plans/audit-and-contracts.md`, мега-план `~/Downloads/perekat-12h-master-prompt.md`.
- **Чего не было:** `docs/research/2026-12-20-perekat-frontier.md` на момент аудита не существовал, поэтому вся картина ниже получена чтением кода.

> **О волнах.** В мега-плане есть фазы 0–4, а не «волны 1–5». Волны ниже реконструированы из списка фич задания и фаз мега-плана: волна 1 — фундамент, волна 2 — экранный конвейер, волна 3 — агентские сценарии, волна 4 — governance, волна 5 — качество и нагрузка.
>
> **Оценки:** S — до половины дня одного агента, M — 1–2 дня, L — больше двух дней. Один агент владеет файлом: в таблицах указан владелец зоны, а не человек.

---

## 0. Сводка аудита в пяти строках

1. Платформенный слой уже есть: `feature`, `event`, `stream`, `task`, `perekat.caps`, `compute.v1`, `screen.v1`, `input.v1`, MCP (stdio + Streamable HTTP), Permission Broker с аудитом.
2. MCP уже умеет tools/resources/prompts и structured output (типизированные `out`-структуры в `internal/mcp/tools.go`), но не использует elicitation, progress, subscriptions, completion и не ограничивает время жизни HTTP-сессий.
3. Экранный конвейер отдаёт полный кадр на каждый запрос: нет `frameId`, кэша, дельты, region crop и профилей качества; жест не привязан к кадру и ориентации.
4. `internal/adb` — хороший CLI-обёртка-одиночка, но без менеджера устройств, переподключения, блокировок на серийный номер и без `adb connect`; `adb.UITree` пишет во фиксированный путь.
5. Уже сейчас `adb` не видит устройств не из-за прав: бинарник лежит в `~/Android/Sdk/platform-tools/adb` (не в `PATH`), `adb devices -l` пуст, USB-устройства Android нет, зато есть три AVD (`hemato34`, `mc_x86_64`, `tonix`) — эмулятор поднимается по требованию.

---

## 1. Карта текущего состояния по зонам

### 1.1 `internal/app/streams.go` (185 строк)

**Что уже есть**
- `installStreamServices` (`streams.go:23`) подключает три потоковых сервиса к `core.Core`: `compute.v1`, `screen.v1`, `input.v1`; фабрики получают `protocol.Identity` пира, поэтому политика и аудит привязаны к устройству-отправителю.
- `screen.v1` (`:32`) закрыт `authorizePeer(..., "screen_capture", ActionRead, false)`; `input.v1` (`:37`) различает чтение дерева и жест (`ActionExecute`).
- `authorizePeer` (`:61`) применяет профиль (`read-only` → отказ на чтение экрана; жест требует `interactive`) и затем `Broker.AuthorizeResult`.
- `injectLocal` (`:92`): `touchInjector` для Android, иначе указатель/клавиатура; `swipe` (`:152`) шлёт шаги с `time.Sleep`.

**Узкие места**
- Нет `frameId`: экран и жест идут разными потоками, координаты можно отправить по устаревшему кадру.
- Нет ориентации в `InputRequest`; на телефоне ориентация меняется, а пиксели жеста приходят из прошлого кадра.
- `injectLocal` не проверяет координаты против размера экрана (adb отклонит только отрицательные, Java зажмёт в границы молча).
- `swipe` не проверяет `ctx` между шагами в `time.Sleep`, на медленном устройстве задерживает отмену.
- Нет ограничения числа одновременных захватов: `MaxStreams` = 64, значит до 64 параллельных `screen.v1`, каждый с полным кодированием.
- Нет кэша последнего кадра на пира, нет ETag/`same`.

**Точки фич:** привязка жеста к кадру/ориентации (W2-3), кэш и дельта (W2-1/W2-2), batch жестов (W3-2), capability-токены вместо глобального профиля (W4-1).

### 1.2 `internal/adb/` (`adb.go` 521 строка, `adb_test.go`)

**Что уже есть**
- `Locate` (`adb.go:67`): `PEREKAT_ADB`, затем `PATH`, затем `ANDROID_HOME`/`ANDROID_SDK_ROOT`/`~/Android/Sdk`.
- `Client` (`:108`) с таймаутом и лимитом вывода; `limitedBuffer` (`:42`); `MaxOutput` 64 MiB.
- `Device`/`List` (`:136`, `:154`) разбирает `adb devices -l` (serial, state, product/model/device/transport, USB).
- `checkSerial` (`:196`) не даёт серийному номеру стать опцией adb; аргументы передаются как argv, без shell.
- `Capture`/`Process` (`:322`, `:332`): `exec-out screencap -p`, ограничение пикселей `MaxCapturePixels` 40 MiB, ресайз, JPEG/PNG, качество.
- `Tap/Swipe/Key/Text` (`:412`–`:501`), `UITree` (`:509`) через `uiautomator dump`.

**Узкие места**
- Нет менеджера: каждый вызов сам `Locate`, нет `adb connect`, `disconnect`, `reconnect`, backoff, отслеживания `offline/unauthorized`.
- `UITree` пишет в фиксированный `/sdcard/perekat-window-dump.xml` (`:505`): два параллельных вызова на одном устройстве затирают друг друга.
- `Text` (`:481`) отказывает в не-ASCII и в большинстве знаков (`safeText` `:472`); нет перевода строки/tab (их можно слать keyevent-ами).
- `Capture` не спрашивает размер/ориентацию экрана и всегда декодирует полный кадр на хосте.
- `Swipe` ограничен 60 с; `Tap`/`Swipe` не проверяют, что точка внутри экрана.
- `List` не различает «adb server не запущен» и «устройств нет»; ошибка старта сервера приходит как обычный текст.
- Нет сериализации команд по устройству (adb сам конкурентен, но `uiautomator` и `input` на одном экране конфликтуют).

**Точки фич:** multi-device и reconnect (W1-1), размер/ориентация (W2-3), уникальный dump (W1-1), расширенный ввод (W3-2).

### 1.3 `internal/llm/` (`llm.go`, `openai.go`, `ollama.go`, `discover.go`, `agent.go`, `toolfallback.go`)

**Что уже есть**
- Провайдеры OpenAI-совместимый и Ollama, стриминг SSE (`openai.go:290`), tool calls в стриме, vision-части через data URI.
- `ValidateBaseURL` (`llm.go:223`): только http/https, loopback по умолчанию, запрет credentials в URL.
- `Discover` (`discover.go:46`): три порта (11434, 8080, 1234), параллельно, таймаут 400 мс, без ошибок наружу.
- `Agent.Ask` (`agent.go:50`): цикл до `MaxSteps` (8 по умолчанию), текстовый fallback вызова инструментов (`toolfallback.go:27`).

**Узкие места**
- Нет fallback-цепочки: один endpoint и одна модель; при 5xx/обрыве всё падает.
- Нет ретраев с backoff и уважения к `Retry-After`; нет отдельного таймаута на первый токен.
- `Agent.Ask` не ограничивает историю: каждый шаг добавляет сообщения, картинки и tool-вывод в `messages` (`:93`, `:112`–`:120`) → рост контекста и памяти.
- Нет учёта `Usage` по шагам и общего бюджета токенов.
- `Discover` жёстко знает три порта; нет кэша возможностей модели (`Capabilities`), хотя `ModelDescriber` объявлен (`llm.go:177`).
- `probeTimeout`/`chatTimeout` живут в `app/agent.go`, а не в `llm`, поэтому CLI и daemon дублируют политику.

**Точки фич:** fallback LLM (W3-4), обрезка контекста (W3-4), бенчмарки (W5-1).

### 1.4 `internal/ipc/` (`ipc.go` 634, `routes.go` 370, `remote_routes.go` 344, `agent_routes.go` 228, `compute_routes.go` 180, `llm_routes.go` 133)

**Что уже есть**
- Unix-сокет `0600` с защитой от гонки удаления (`ipc.go:57`–`:65`, `:68`), HTTP-сервер, JSON-конверт ошибок `{"error":{"code","message"}}` (`:295`), клиент с dial-таймаутом 3 с (`:304`).
- TCP-интерфейс для браузера с токеном (`:188`); токен в query разрешён только для `GET /fs/*`, `/qr`, `/events` (`:203`).
- Маршруты: устройства/файлы/буфер/настройки/релей/передачи/события (`routes.go`), remote screen/gesture/ui_tree (`remote_routes.go:113`), агентская политика/одобрения/аудит/MCP (`agent_routes.go:68`), compute локально и удалённо (`compute_routes.go:87`), LLM SSE (`llm_routes.go:55`).

**Узкие места**
- Нет маршрутов batch, macros, frames/sessions, capability-токенов, профилей настроек, doctor.
- `/screen` (`remote_routes.go:138`) отдаёт голые байты без `ETag`, `frameId`, региона и профиля качества; локальный экран всегда PNG (`:190`).
- `/device/gesture` (`:201`) не принимает `frameId`/ориентацию; ошибки adb-ввода маппятся в 502 без кода стадии.
- `act` (`routes.go:36`) отвечает 400 на любую ошибку — агент не отличит «нет прав» от «плохой аргумент».
- `/agent/audit` (`agent_routes.go:208`) умеет только `offset`/`limit`: нет фильтров по инструменту/устройству/решению/времени, нет курсора.
- Нет лимита на размер тела у большинства POST (кроме upload/UI), нет request id и структурированной длительности.
- `POST /agent/approvals` — long-poll до 120 с; при отмене клиента контекст рвётся, но UI не получает отдельного статуса.
- Агентский HTTP-мост (`mcpbridge.go`) держит bearer-токен на весь сервер; один токен — все клиенты, нет идентичности клиента в аудите.

**Точки фич:** frames/gesture (W2-3), batch/macros (W3-1/W3-2), tokens (W4-1), audit filters (W4-2), profiles/doctor (W4-4).

### 1.5 `internal/mcp/` (`mcp.go` 219, `tools.go` 607, `http.go` 78, `resources.go` 147, `prompts.go` 104, `sensitive.go` 36, `token.go` 33, `install.go` 221, `config.go` 42, `client.go` 230)

**Что уже есть**
- SDK `github.com/modelcontextprotocol/go-sdk v1.9.1`; `Server.Run` по stdio (`mcp.go:134`) и `RunHTTP` — Streamable HTTP (`http.go:20`).
- 23 инструмента (`tools.go:18`), каждый зовёт `authorize` → демон → broker; `policyDevice` (`mcp.go:160`) переводит имя устройства в id, а `adb:` считает локальным.
- Ресурсы: `perekat://devices`, шаблоны fs/clipboard/task-logs (`resources.go:17`); промпты: collect-logs, transfer, run-remote-build, work-with-tablet (`prompts.go:11`).
- Structured output: инструменты возвращают типизированные `out`-структуры (SDK сам строит output schema).
- `Sensitive`/`safeClips` (`sensitive.go:16`, `:28`) фильтруют буфер обмена перед попаданием в контекст модели.
- `LoadToken` (`token.go:14`): env или файл `mcp-token` 0600.
- `install.go`/`config.go`: генерация и аккуратная запись конфигов 9 клиентов, бэкапы, dry-run.

**Узкие места**
- `RunHTTP` не задаёт `SessionTimeout` (сессии живут вечно), не использует `EventStore` (нет resumption), нет `Stateless`-режима для встроенного в процесс сервера.
- Нет elicitation, progress-уведомлений, подписок на ресурсы, completion, keepalive.
- `perekat mcp --http` печатает bearer-токен в stderr (`cmd/perekat/main.go:264`–`:265`) — токен попадает в терминал, логи и историю.
- Один глобальный bearer-токен не даёт идентичности клиента в аудите.
- Ошибки инструментов возвращаются Go-ошибкой: SDK превращает в текст, но `IsError` и машиночитаемого кода нет.
- Нет лимита на размер ресурса `perekat://tasks/{id}/logs` сверх `maxLogBytes` (есть), но нет курсора/подписки.
- `resources.go` не проверяет `device` на `self`/adb для clipboard.

**Точки фич:** MCP-сессии и протокольная полнота (W1-2), elicitation (W4-3), capability-токены (W4-1), progress для compute (W3-3).

### 1.6 `android/.../ScreenCapture.java` (281) и `PerekatAccessibilityService.java` (228)

**ScreenCapture**
- MediaProjection по требованию, один кадр за раз (`busy`), виртуальный дисплей живёт один кадр, консент с диалогом, на Android 14+ проекция одноразовая (`singleUse`, `:46`), таймаут кадра 10 с (`:228`), JPЕG q80 фиксированного качества и полного разрешения (`:266`), RGBA → Bitmap → JPEG с двумя битмапами (`:253`–`:275`).
- Узкие места: нет параметров качества/ширины/региона, нет `frameId`, нет ориентации в ответе, нет кэша и дельты, полный кадр всегда, риск OOM на больших экранах, консент на каждый кадр на Android 14+.

**PerekatAccessibilityService**
- Дерево с лимитами (2000 узлов, глубина 60, текст 200), жесты в долях экрана, `dispatchGesture` без колбэка (`:145`), `type` через `ACTION_SET_TEXT` (`:153`), `back/home/recents`.
- Узкие места: нет результата жеста (успех/провал/завершение), нет `scroll`, нет `frameId`/ориентации, нет кэша узлов, дерево читается целиком по запросу.

**Мост (`CoreService.java`, `internal/phone/phone.go`)**
- `POST /host/screen` принимает только байты или `?error=` (`phone.go:136`); `POST /host/display` принимает размер (`:174`); `POST /host/accessibility` (`:162`); `screen`/`gesture`/`ui` идут через очередь `host/next` (`CoreService.java:403`–`:458`).
- Узкие места: у кадра нет метаданных (размер, поворот, время, id); `frameQueue` (`phonehost/device.go:42`) держит один запрос и выбрасывает поздний кадр; нет кэша последнего кадра; `SetDisplaySize` не различает поворот и физический размер.

### 1.7 `internal/compute/`, `internal/core/mux.go`, `internal/settings/`

**compute** (`manager.go` 284, `recipe.go` 391, `remote.go` 349, `runner.go` 307)
- Есть: каталог рецептов с типизированными входами и workspace-песочницей (`recipe.go:201`, `:295`), менеджер задач с логами в файл (`manager.go:87`), отмена, лимиты вывода и изоляция (`runner.go:108`, `:191`), remote `compute.v1` с авторизацией на каждую операцию и follow логов (`remote.go:111`, `:166`, `:226`).
- Нет: очереди и планировщика (Submit сразу стартует горутину), ограничения конкурентности, учёта CPU/RAM при приёме, очистки завершённых задач (map растёт вечно), персистентности задач через рестарт, batch-приёма, приоритетов и квот по устройству/пиру.
- Мелочи: `List` (`manager.go:178`) сортирует вставками O(n²); `Logs` читает файл, пока писатель дописывает (безопасно на уровне ОС, но `more` может быть неточным на границе).

**core/mux.go** (584)
- Есть: `StreamServices` с фабриками на пира, `authorizeStream` как allowlist сервисов (`:242`), `screen.v1` с жёсткими границами (`:276`–`:290`), `EncodeScreen` с ресайзом и проверкой пикселей/байт (`:415`), `input.v1` с валидацией (`mux_input.go:62`), `RequestScreen`/`RequestInput`.
- Нет: `frameId`, кэша, дельты, региона, именованных профилей качества, ориентации; `EncodeScreen` не проверяет `ctx` (таймаут действует только на захват); захваты разных потоков не сериализуются.

**settings** (`store.go` 239)
- Есть: формат v2, миграция v1 с бэкапом, регистрация namespace/ключей, атомарная запись с fsync и 0600 (`:213`), `Get/Set/Snapshot`.
- Нет: именованных профилей конфигурации, подписки на изменения, хранения секретов (значения лежат открытым JSON), экспорта/импорта, валидации типов сверх JSON.

### 1.8 `internal/agentpolicy/` (для контекста governance)

- Есть: три профиля, `AuthorizeResult` (`broker.go:192`), long-poll одобрения с таймаутом 120 с и грантами на 15 минут (`:288`, `:355`), JSONL-аудит 0600 с `RedactArgs` (`audit.go:62`, `:84`, `:150`), сохранение политики в `agent_policy.json`.
- Нет: именованных capability-токенов, фильтров и ротации аудита, заполнения `Client`/`Outcome`/`Bytes`, привязки гранта к кадру/сессии, отзыва грантов по токену.

---

## 2. Волны: конкретные изменения

### Волна 1 — фундамент (P0, разблокирует остальное)

| ID | Что | Файлы | Новые типы/API | Тесты | Размер | Зависит от |
|---|---|---|---|---|---|---|
| **W1-1** | Менеджер ADB: несколько устройств, переподключение, блокировки | `internal/adb/manager.go` (новый), `adb.go` | `Manager{Client, Track bool}`, `Start(ctx)`, `Devices()`, `Choose(query)`, `Ensure(serial)`, `Connect(hostport)`, `Disconnect`, `WithDevice(ctx, serial, fn)` (сериализация), `ScreenSize(serial)`, `Orientation(serial)`; уникальный dump-путь `perekat-dump-<rand>.xml` | `manager_test.go` с фейковым adb-скриптом; reconnect/backoff; два параллельных `UITree` не затирают друг друга; парсинг `track-devices` | M | — |
| **W1-2** | MCP-сессии и протокольная полнота | `internal/mcp/http.go`, `mcp.go`, `tools.go`, `resources.go`, `prompts.go` | `HTTPOptions{Addr, Token, SessionTimeout, Stateless, EventStore}`; `NewServerOptions` с `Instructions`, `KeepAlive`, `CompletionHandler`, `SubscribeHandler`; progress и `session.Log`; `IsError` + структурированный код ошибки в `CallToolResult`; убрать печать токена в stderr | `http_test.go`: две сессии, истечение, 401/403, keepalive; `tools_test.go`: ошибка инструмента как `IsError`; `mcp_test.go`: `instructions` и completion | M | — |
| **W1-3** | Единая редакция секретов | `internal/redact/redact.go` (новый), `internal/mcp/sensitive.go`, `internal/agentpolicy/audit.go`, `internal/app/app.go` | `redact.Text(string) string`, `redact.Args(map[string]string)`, `redact.Handler(slog.Handler)`; правила: приватные ключи, `password|secret|token|api_key|authorization`, bearer, префиксы `sk-|ghp_|xox`, карты, высокоэнтропийные строки ≥ 32; исключения для путей и id | `redact_test.go` (позитив/негатив), `audit_test.go`: секрет не попадает в JSONL, `app_test.go`: лог-строка редактируется | S | — |
| **W1-4** | Базовый doctor и профили настроек (фундамент W4-4) | `cmd/perekat/doctor.go` (новый), `cmd/perekat/main.go`, `internal/settings/store.go` | `settings.OpenProfile(path, name)`, `settings.Profiles(path)`, `settings.ValidateName`; doctor проверяет сокет, демон, сеть, релей, adb, MCP HTTP, LLM, права файлов; без `--fix` ничего не меняет | `settings/store_test.go`: профиль читается отдельно, v2-файл не ломается; `cmd/perekat` smoke-тест doctor на пустом каталоге | S/M | — |

**Критерий выхода волны 1:** `go test -race` зелёный по `adb`, `mcp`, `redact`, `settings`, `agentpolicy`; `perekat doctor` показывает adb и MCP; MCP HTTP переживает перезапуск клиента и закрывает простаивающие сессии.

### Волна 2 — экранный конвейер (P1, максимальная ценность для агента)

| ID | Что | Файлы | Новые типы/API | Тесты | Размер | Зависит от |
|---|---|---|---|---|---|---|
| **W2-1** | Кадр как объект: `frameId`, метаданные, кэш | `internal/core/mux.go`, `internal/screen/cache.go` (новый), `internal/ipc/remote_routes.go`, `internal/app/streams.go` | `screenRequest{LastFrameID, Profile, Region}`; `screenHeader{FrameID, Width, Height, Orientation, Hash, Same, Tiles}`; `screen.Cache` (LRU на пира/устройство, TTL 30 с, max 8 кадров); `screen.Frame{ID, Data, W, H, Orientation, Hash, At}` | `cache_test.go` (LRU/TTL/одновременный доступ), `mux_test.go`: повторный запрос отдаёт `Same` без байт, `remote_routes_test.go`: `ETag`/`If-None-Match` | M | W2-контракт |
| **W2-2** | Дельта-диф и region crop | `internal/screen/diff.go` (новый), `internal/core/mux.go`, `internal/adb/adb.go`, `android/.../ScreenCapture.java`, `PerekatAccessibilityService.java` (не обязательно), `internal/phone/phone.go` | `screen.Tile{Index, X, Y, W, H, Hash, Data}`; `Diff(prev, next, tile 64) []Tile`; `Crop(img, Region)`; профили `thumb|read|sharp|ocr`; в Java: `capture(region, maxWidth, quality)` и метаданные в `POST /host/screen?width=&height=&rotation=&ts=` | `diff_test.go`: неизменный кадр → 0 плиток, одна кнопка → 1–2 плитки; `crop_test.go`; `adb_test.go`: region меньше исходного; Java — сборка и ручной кадр | L | W2-1, W1-1 |
| **W2-3** | Привязка жеста к кадру и ориентации | `internal/core/mux_input.go`, `internal/app/streams.go`, `internal/ipc/remote_routes.go`, `internal/phonehost/device.go`, `internal/input/input_phone.go`, `cmd/perekat/device.go` | `InputRequest{FrameID, Orientation, ScreenWidth, ScreenHeight}`; `InputResult{FrameID, Stale bool}`; на сервере `screen.Cache.LastFrame(peer, device)`; ошибка `stale_frame` с подсказкой «снимите экран заново»; проверка ориентации и границ; `DeviceGesture{FrameID}` | `mux_input_test.go`: неверный frameId → отказ, верный → успех; поворот → отказ; границы; `remote_routes_test.go` | M | W2-1, W1-1 |

**Контракт W2 (заморозить до кода):**
```go
// internal/screen
type Region struct{ X, Y, W, H int }
type Profile string // thumb, read, sharp, ocr
type Meta struct {
    ID          string
    Width       int
    Height      int
    Orientation string // portrait, landscape, ...
    Hash        string
    At          time.Time
}
```
Правило совместимости: новые поля `screenRequest`/`screenHeader`/`InputRequest` — необязательные; старый пир их игнорирует, новый при отсутствии `FrameID` ведёт себя как раньше. Фича включается только при `perekat.caps` `screen.diff>=1`, `screen.region>=1`, `input.frame>=1`.

### Волна 3 — агентские сценарии (P1)

| ID | Что | Файлы | Новые типы/API | Тесты | Размер | Зависит от |
|---|---|---|---|---|---|---|
| **W3-1** | Макросы | `internal/macro/macro.go` (новый), `internal/ipc/routes.go` (или `macro_routes.go`), `internal/mcp/tools.go` | `macro.Step{Device, Op, Args, WaitMs, ExpectFrameChanged bool}`; `macro.Macro{Name, Steps, CreatedAt}`; хранение в `settings` namespace `macros`; `GET/POST/DELETE /macros`, `POST /macros/{name}/run`; MCP `perekat_macro_list`, `perekat_macro_run`; каждый шаг проходит тот же authorize, что одиночный жест | `macro_test.go`: порядок, отмена, ошибка шага останавливает; `ipc` тест: макрос не обходит broker | M | W2-3 |
| **W3-2** | Batch жестов и ввода | `internal/ipc/remote_routes.go`, `internal/core/mux_input.go`, `internal/mcp/tools.go`, `internal/adb/adb.go` | `DeviceBatch{Device, FrameID, Steps []DeviceGesture}`; `POST /device/batch`; MCP `perekat_device_batch`; одно одобрение на весь план (summary со списком), но проверка профиля/пути на каждом шаге; adb: последовательные `input` без перезапуска shell там, где можно | `remote_routes_test.go`: один отказ отменяет весь batch; `mux_input_test.go`: общий frameId; `adb_test.go` | S/M | W2-3 |
| **W3-3** | Планировщик compute | `internal/compute/scheduler.go` (новый), `manager.go`, `remote.go`, `internal/ipc/compute_routes.go` | `Scheduler{MaxConcurrent, MaxQueue, Recipes map[string]int, CPU, Mem}`; `Submit` → `queued`, `runNext`, `admit(job) bool`, `Cancel` снимает из очереди; `Task.QueuePos`; лимиты из `perekat.caps`; `index.json` для восстановления очереди после рестарта (running → failed при старте) | `scheduler_test.go`: не больше N одновременно, очередь FIFO, отмена в очереди, отказ при переполнении, память; `manager_test.go` под `-race` | M | W1-2 (caps), W4-контракт |
| **W3-4** | Fallback LLM и бюджет контекста | `internal/llm/chain.go` (новый), `agent.go`, `internal/app/agent.go`, `internal/app/llmroutes.go` | `Chain{Providers []Provider, Retry, PerTryTimeout}` реализует `Provider`; `AgentConfig.Fallbacks []Endpoint`; `trimMessages(messages, maxBytes)` сохраняет system + последние N и урезает tool-вывод; `Usage` суммируется и публикуется в событие | `chain_test.go`: 500 → второй провайдер, 400 → без ретрая; `agent_test.go`: контекст не растёт бесконечно; `llm_routes_test.go` | S/M | — |

### Волна 4 — governance (P1)

| ID | Что | Файлы | Новые типы/API | Тесты | Размер | Зависит от |
|---|---|---|---|---|---|---|
| **W4-1** | Capability-токены агентов | `internal/agentpolicy/token.go` (новый), `broker.go`, `internal/mcp/http.go`, `internal/ipc/agent_routes.go` | `Token{ID, Name, Profile, Roots, AllowedTools, ExpiresAt, Revoked, Hash}`; хранилище `agent_tokens.json` 0600, в файле только sha256; `Broker.WithToken(token)` или `AuthorizeToken(ctx, tok, req)`; MCP HTTP bearer → token id; IPC `GET/POST/DELETE /agent/tokens`; CLI `perekat agent token ...`; аудит пишет `token` | `token_test.go`: истечение, отзыв, чужой токен; `broker_test.go`: токен не расширяет профиль; `http_test.go`: токен даёт доступ | M | W1-2 |
| **W4-2** | Аудит-журнал: фильтры, результат, ротация | `internal/agentpolicy/audit.go`, `broker.go`, `internal/ipc/agent_routes.go` | `AuditQuery{Tool, Device, Decision, Since, Until, Offset, Limit}`; `ReadQuery`; поля `client`, `outcome`, `bytes` заполняются вызывающим; ротация `mcp-YYYYMM.jsonl` при смене месяца (без удаления); `GET /agent/audit?tool=&device=&decision=&since=` | `audit_test.go`: фильтры, ротация, конкурентная запись; `agent_routes_test.go` | S | W1-3 |
| **W4-3** | MCP elicitation и одобрения | `internal/mcp/tools.go`, `internal/mcp/server.go` (или `mcp.go`), `internal/app/mcpbridge.go` | Перед опасным действием сервер пробует `session.Elicit` со схемой `{confirm: bool, reason: string}`; отказ клиента не отменяет broker-одобрение, а только уточняет; elicitation не заменяет broker; прогресс для долгих compute-логов | `tools_test.go` с фейковой сессией: клиент подтвердил/отказался; broker всё равно спрошен; `mcpbridge_test.go` | M | W1-2 |
| **W4-4** | Профили конфигов и `doctor --fix` | `internal/settings/store.go`, `cmd/perekat/doctor.go`, `cmd/perekat/main.go` | `settings.Profiles`, `OpenProfile`, `DiffProfiles`; CLI `perekat config list|show|use`; `doctor --fix [--yes]`: снять устаревший сокет, chmod каталога идентичности и токена, запустить adb server, почистить истёкшие гранты, проверить JSON настроек; опасные правки — только с `--yes` | `store_test.go`: два профиля независимы; `doctor_test.go`: `--fix` не трогает валидный сокет, трогает устаревший | S/M | W1-4, W4-2 |

### Волна 5 — качество и нагрузка (P2)

| ID | Что | Файлы | Что мерить | Размер |
|---|---|---|---|---|
| **W5-1** | Бенчмарки горячих путей | новые `*_bench_test.go`: `internal/screen`, `internal/compute`, `internal/mcp`, `internal/agentpolicy`, `internal/settings` | `encode` 1080p/1440p PNG/JPEG, профили и регион; `diff` неизменного и частичного кадра; `submit` 100 задач в планировщик; `MCP tools/call` на фейковом демоне; `audit append/read`; `settings.Set` (цена fsync) | M |
| **W5-2** | Нагрузка и хаос под `-race` | `internal/stream` (есть bench), новые `stress_test.go` в `stream`, `mcp`, `compute` | 50+ потоков, разрыв соединения, отмена контекстов, переполнение кредита, утечки горутин (`goleak` или ручной счётчик); 16 конкурентных compute под лимитом памяти; 20 MCP-сессий | M |
| **W5-3** | Фаззинг | новые `Fuzz*` в `internal/mcp` (JSON-RPC вход), `internal/stream` (кадр), `internal/screen` (заголовок/регион) | паника/зависание/рост памяти; корпус из реальных кадров | S/M |

**Критерий выхода волны 5:** зафиксированные числа до/после в этом же документе (раздел 6), ни одного падения `-race`, фаззинг без находок за 10 минут на каждый таргет.

---

## 3. Порядок работ и параллелизация

### 3.1 Владение файлами (один агент — один файл)

| Владелец | Зона | Файлы |
|---|---|---|
| **A** | ADB | `internal/adb/adb.go`, `internal/adb/manager.go`, `internal/adb/*_test.go` |
| **B** | MCP | `internal/mcp/*.go` (все файлы пакета) |
| **C** | Экран/ядро | `internal/core/mux.go`, `internal/core/mux_input.go`, `internal/screen/*.go` |
| **D** | Android | `android/src/io/github/charg3d/perekat/ScreenCapture.java`, `PerekatAccessibilityService.java`, `CoreService.java` (только host-мост) |
| **E** | IPC | `internal/ipc/*.go` |
| **F** | Compute + политика | `internal/compute/*.go`, `internal/agentpolicy/*.go` |
| **G** | LLM + сборка app | `internal/llm/*.go`, `internal/app/streams.go`, `llmroutes.go`, `mcptools.go`, `mcpbridge.go`, `agent.go` |
| **H** | Настройки + CLI | `internal/settings/*.go`, `cmd/perekat/*.go` |
| **I** | QA | только **новые** файлы `*_bench_test.go`, `*_stress_test.go`, `*_fuzz_test.go` после мержа владельца |

### 3.2 Граф зависимостей

```
W2-контракт (C) ──► W2-1 (C/E) ──► W2-2 (C/A/D) ──► W2-3 (C/E/D) ──► W3-1 (E/B) ──► W3-2 (E/B/A)
W1-1 (A) ─────────────▲
W1-2 (B) ──► W3-3 (F) ──► W4-1 (F/B/E) ──► W4-3 (B/G)
W1-3 (F/B) ──► W4-2 (F/E)
W1-4 (H) ──► W4-4 (H)
W3-4 (G) — независимо
W5-* (I) — после соответствующих владельцев
```

### 3.3 Раскладка 12 часов

| Часы | Что |
|---|---|
| 0:00–0:45 | Заморозить контракты: `internal/screen` типы, поля `screenRequest/Header` и `InputRequest`, `HTTPOptions`, `Token`, `Scheduler`. Все владельцы читают этот раздел и подтверждают сигнатуры в issue/PR. |
| 0:45–4:00 | **Волна 1 параллельно:** A (W1-1), B (W1-2), F+B (W1-3), H (W1-4). E тем временем готовит тесты маршрутов, C замораживает контракт W2. |
| 4:00–7:00 | **Волна 2 параллельно:** C (W2-1/W2-2 ядро), D (Java-часть W2-2), E (маршруты W2-1/W2-3). A доделывает размер/ориентацию для adb. |
| 7:00–9:30 | **Волна 3:** F (W3-3), G (W3-4), E+B (W3-1/W3-2 после W2-3). |
| 9:30–11:00 | **Волна 4:** F (W4-1/W4-2), B+G (W4-3), H (W4-4). |
| 11:00–12:00 | **Волна 5** + интеграция: `go test -race ./internal/... ./cmd/... -count=1`, `go vet`, `GOOS=windows go build ./...`, бенчмарки, запись цифр в раздел 6. |

Правило слияния: владелец пакета держит зелёными свои тесты; координатор сливает только после `go test -race` по затронутым пакетам и `go vet`.

---

## 4. Риски, инварианты и что не трогаем

### 4.1 Жёсткие инварианты (нарушение = блокер)

1. **`protocol.Version = 8`** (`internal/protocol/packet.go:15`) не меняется; поведение `kdeconnect.*` пакетов не ломается; новые возможности идут через `perekat.*` и `perekat.caps`.
2. **MCP stdio: stdout — только однострочный JSON-RPC.** Никаких баннеров, `fmt.Println`, паник с выводом в stdout. Логи, отладка, токены — в stderr или файл. Тест на это обязателен.
3. **Permission Broker не обходится.** Аннотации MCP — подсказки. Каждый новый маршрут/поток/инструмент/шаг макроса вызывает broker; batch и макрос не могут заменить проверку шага одной внешней проверкой.
3. **Path sandbox:** новые файловые операции идут через существующую проверку `Resolve`/`contained`; симлинки резолвятся; `..` и корень `/` отклоняются.
4. **Ограниченная память:** любой новый парсер потока/кадра/JSON-RPC имеет лимит (`maxStreamHeader`, `MaxOutput`, `MaxCapturePixels`, `maxRemoteRequest`).
5. **Совместимость:** старый пир без `perekat.caps` видит прежнее поведение; новые поля JSON необязательные и игнорируются.
6. **Атомарность:** настройки и токены пишутся temp+fsync+rename с 0600; аудит только дописывается.
7. **Никакого shell** в compute/runcommand без `allowShell`; adb-аргументы — argv.

### 4.2 Риски волн

| Риск | Волна | Вероятность | Влияние | Смягчение |
|---|---|---|---|---|
| Дельта-диф ломает картинку (плитки не совпадают с полным кадром) | 2 | средняя | высокое | считать хэш всего кадра; тест «склейка плиток == полный кадр»; фолбэк на полный кадр при любом несовпадении |
| `frameId` устарел между захватом и жестом | 2 | высокая | среднее | TTL кэша 30 с, явная ошибка `stale_frame`, агент в промпте учится снимать заново |
| Android 14: консент на каждый кадр | 2 | высокая | высокое | кэш кадров и дельта на стороне хоста; в Java — минимум повторных захватов; документировать, что на 14+ каждый новый кадр требует консента |
| Ориентация: координаты кадра и текущего экрана расходятся | 2 | высокая | высокое | ориентация в заголовке кадра и в жесте; отказ при несовпадении; тест на поворот |
| Гонки adb: два `UITree` на одном serial | 1 | высокая | среднее | уникальный dump-путь + `WithDevice` |
| MCP-сессия держит память вечно | 1 | высокая | среднее | `SessionTimeout` 30 мин, закрытие по keepalive, тест на истечение |
| Токен утекает в stderr/логи | 1/4 | средняя | высокое | убрать печать; редакция; хранить только хэш; тест «токена нет в выводе» |
| Планировщик допускает больше памяти, чем есть | 3 | средняя | высокое | аккаунтинг по `Limits.Mem`, отказ при переподписке, тест |
| Capability-токен расширяет профиль | 4 | средняя | высокое | токен только сужает: эффективный профиль = min(профиль брокера, профиль токена); тест |
| Fallback LLM отправляет данные не тому серверу | 3 | средняя | высокое | каждый endpoint проходит `ValidateBaseURL`; fallback только из явной конфигурации |
| Профили настроек расходятся с `settings.json` | 4 | средняя | среднее | профиль = отдельный файл; активный профиль не переписывает базовый; тест на независимость |
| Бенчмарки меряют не то (шум, кэш) | 5 | средняя | низкое | фиксировать окружение и `-benchtime`; сравнивать до/после на одной машине |

### 4.3 Что не трогаем

- **Дизайн UI** (`internal/ui/frontend/`: вёрстка, стили, раскладка) — вне этого плана; агентская панель это отдельный дизайн-трек.
- `protocol.Version`, семантику `kdeconnect.*`, pair/handshake.
- Релизный/подписной контур Android (`lineops-release.jks` и т.п.).
- Пользовательские данные: не удалять аудит, настройки, логи, `paired.json`.

---

## 5. Что проверять на планшете, а что на эмуляторе

### 5.1 Факты на сейчас

- `adb` есть в `~/Android/Sdk/platform-tools/adb`, но **не в `PATH`**; `adb devices -l` пуст.
- USB-устройства Android в системе не видно; AVD есть: `hemato34`, `mc_x86_64`, `tonix`, system image `android-34`.
- То есть «adb не видит устройств» сейчас означает «нет подключённого устройства», а не ошибку прав. `perekat` найдёт adb через `~/Android/Sdk` (fallback в `Locate`).

### 5.2 Реальный планшет/телефон (обязательно)

- MediaProjection: диалог согласия, поведение Android 14+ (одноразовая проекция), отзыв разрешения.
- Accessibility service: реальные жесты, `dispatchGesture` (успех/провал), ввод текста, `back/home/recents`.
- Ориентация и размер экрана: поворот, `POST /host/display`, привязка жеста к `frameId`.
- Реальный adb по USB и Wi-Fi (авторизация ключа, `unauthorized`, `offline`, `adb pair`).
- `uiautomator dump` на конкретной прошивке (может висеть/падать), дерево реальных приложений, secure-экраны.
- Скорость JPEG-кодирования, память при больших экранах, поведение `busy`/таймаута 10 с.
- Конечный автомат `frameQueue` под медленным UI.

### 5.3 Эмулятор (быстро и воспроизводимо)

- Вся логика `internal/adb`: парсинг `devices -l`, `track-devices`, reconnect, сериализация, уникальный dump, `wm size`, ориентация (эмулятор умеет менять поворот).
- Менеджер потоков, IPC-маршруты, MCP HTTP/сессии, capability-токены, аудит, настройки, планировщик compute, fallback LLM (локальный сервер на хосте), bенчмарки и stress-тесты.
- Дельта-диф и кэш на синтетических кадрах (сгенерированные изображения), а не только на реальном экране.
- Java-часть, меняющая `ScreenCapture`, на эмуляторе проверяется только на сборку и отсутствие падений; смысл (качество, регион, консент) — на планшете.

### 5.4 Как поднять проверку

```sh
export PATH="$HOME/Android/Sdk/platform-tools:$HOME/Android/Sdk/emulator:$PATH"
adb start-server
emulator -avd tonix &        # или mc_x86_64
adb wait-for-device
adb devices -l
```

Для планшета: включить «Отладка по USB» или «Беспроводная отладка», затем `adb pair <host>:<port>` и `adb connect <host>:<port>`; `adb devices -l` должен показать `device`, а не `unauthorized`.

---

## 6. Базовые линии (заполняется после прогона)

| Метрика | Команда | До | После |
|---|---|---|---|
| Сборка | `go build ./...` | OK | — |
| Тесты затронутых пакетов | `go test ./internal/{mcp,adb,llm,compute,settings,ipc,core,app,agentpolicy,stream} -count=1` | 9 пакетов зелёные; `internal/core` — **FAIL** (см. ниже) | — |
| `-race` | `go test -race ./internal/... -count=1` | не прогонялся | — |
| Ветка Windows | `GOOS=windows go build ./...` | не прогонялся | — |
| Бенчмарки | `go test -bench . -benchtime=2s ./internal/{screen,compute,mcp,agentpolicy,settings}` | — | — |

**Известное падение базовой линии (до волн):**
```
--- FAIL: TestChaosStreamsSurviveDisconnectAndHandover (450.23s)
    --- FAIL: .../handover (450.12s)
        mux_chaos_test.go:207: context canceled
```
Факт: запись в новый поток после handover падает с `context canceled`. Подозрение: тест использует один `context.WithTimeout(30s)` (`mux_chaos_test.go:140`) на весь сценарий, а более ранние ожидания (`waitClosed` на обработчиках, `waitStreamEnd`) съедают этот бюджет; к строке 207 контекст уже истёк. Это может быть дефект теста, а не handover, но пока не доказано обратное — результаты хаос-теста нельзя считать зелёными. Триаж поручается владельцу C/QA в начале волны 1.

> Числа вписываются владельцем QA после прогона; пустая ячейка означает «не измерено», а не «ноль».

---

## 7. Открытые вопросы к координатору

1. **Волны.** В мега-плане нет явных волн 1–5; подтвердить, что раскладка из раздела 2 соответствует замыслу, или прислать исходную нумерацию.
2. **Дельта v1.** Достаточно ли «тот же кадр → `Same` без байт» в первой итерации, а плиточная дельта — во второй? Это режет W2-2 с L до M.
3. **Capability-токены.** Заменяют ли они профиль брокера или только сужают его? В плане принято «только сужают».
4. **Приоритет.** Если 12 часов не хватает, что режем первым: region crop в Java, batch, планировщик или профили конфигов? Предлагаемый порядок: W2-3 → W1-1 → W1-2 → W4-1 → W2-1 → W3-3 → W4-2 → остальное.

---

## 8. Волна 1: результаты гейта

**Дата:** 2026-12-20. **Ветка:** `design/platform-expansion`. **Состояние:** гейт зелёный.

| Команда | Итог | Что было |
|---|---|---|
| `go vet ./internal/... ./cmd/...` | PASS | Сначала FAIL: тестовые демоны (`fakeDaemon`, `mockDaemon`, `tabletDaemon`) не реализовали новый `Audit` интерфейса `mcp.Daemon`. |
| `go test -race ./internal/... -count=1` | PASS | Сначала FAIL: `TestMCPToolsDenied` ждал старое `not authorized`, а отказ теперь объясняет профиль и следующий шаг. |
| `go test -tags phone ./internal/...` | PASS | Сначала FAIL: `TestSettingsDefaults` и `TestClientOverUnixSocket` падали, потому что на телефонной сборке папка загрузок пуста до отчёта Android-приложения. |
| `GOOS=windows go build ./cmd/... ./internal/...` | PASS | Падений не было. |
| `node internal/ui/frontend/agents/preview_test.mjs` | PASS | Путь из задания (`.../tests/preview_test.mjs`) не существует; тест лежит в `.../agents/`. 14 из 14. |

**Что починено (по корневой причине, с регрессией):**

1. Тестовые демоны дополнены `Audit`, чтобы интерфейс `mcp.Daemon` снова удовлетворялся.
2. `TestMCPToolsDenied` проверяет содержательный отказ (`does not allow`, `Nothing was changed`) вместо устаревшей строки.
3. `desktop.DownloadsDir` на телефоне падает на `os.TempDir`, пока приложение не сообщило свою папку; регрессия `TestDownloadsDirFallback`.
4. Bearer-токен больше не печатается в stderr: `mcp.HTTPHint` называет адрес, файл `mcp-token` или `PEREKAT_MCP_TOKEN` и способ ротации; регрессия `TestHTTPHintHidesToken`.

**Коммиты:** `6a979e6` MCP-ядро, `5c4512a` mux при handover, `ed1b336` подсказка о токене, `5a04240` MCP-CLI, `5c4f7b5` папка загрузок на телефоне.

**Осталось:** `docs/research/2026-12-20-perekat-frontier.md` и собранный бинарник `perekat` в корне не закоммичены; пуш не выполнялся.

---

## 9. Волна 2: результаты гейта

**Дата:** 2026-12-21. **Ветка:** `design/platform-expansion`. **Состояние:** гейт зелёный.

| Команда | Итог | Что было |
|---|---|---|
| `go vet ./internal/... ./cmd/...` | PASS | Падений не было. |
| `go test -race ./internal/... -count=1` | PASS | Сначала FAIL `TestADBUITreeRoute` (`internal/ipc`): фейковый adb искал литерал `cat /sdcard/perekat-window-dump.xml`, а `UITree` теперь читает файл со случайным именем. |
| `go test -tags phone ./internal/...` | PASS | Падений не было. |
| `GOOS=windows go build ./cmd/... ./internal/...` | PASS | Падений не было. |
| `node internal/ui/frontend/agents/preview_test.mjs` | PASS | 14 из 14. |

**Что починено (по корневой причине, с регрессией):**

1. `TestADBUITreeRoute`: фейк отвечает на префикс `cat /sdcard/perekat-window-`, а не на старый фиксированный путь. Сам `UITree` уже покрыт `TestUITreeUsesAFreshPath`, который проверяет два разных пути за два вызова.

**Интеграционные хвосты волны 2:**

- `core.InputRequest` (и `ipc.DeviceGesture`) получили `frameId`/`orientation`; `guardGesture` проверяет их через `screen.Bind`, поэтому жест, нарисованный на другом кадре или при другой ориентации, отклоняется до инъекции. Старый клиент без полей ведёт себя как раньше.
- `internal/core/fsjobs.go`: клиент `fs.v1` с `read.batch`/`write.batch`; `copyContent` шлёт по 4 чанка за запрос и откатывается к одиночным запросам, если пир ответил «unknown file operation». Покрыто `TestFSClientBatches` и `TestFSPasteAcrossDevices`.
- Передача `ScreenCapture.Options` из `CoreService`/`phonehost` не сделана: она требует протащить регион/качество через `screen.v1` → `desktop.Capture` → `phonehost` → Java, а Java-часть здесь не собирается и не проверяется. Конвейер уже режет и кодирует кадр после захвата, так что смысл только в экономии на телефоне.

**Коммиты:** `72f8f7d` экран, `792ce32` adb, `2043d49` транспорт, `d319e0f` интеграция.

**Осталось:** пуш не выполнялся; `ScreenCapture.Options` из Java не подключены.

---

## 10. Волна 3: результаты гейта

**Дата:** 2026-12-21. **Ветка:** `design/platform-expansion`. **Состояние:** гейт зелёный.

| Команда | Итог | Что было |
|---|---|---|
| `go vet ./internal/... ./cmd/...` | PASS | Падений не было. |
| `go test -race ./internal/... -count=1` | PASS | Падений не было; пакеты `macros`, `swarm`, `compute`, `llm` проходят под `-race`. |
| `go test -tags phone ./internal/...` | PASS | Падений не было. |
| `GOOS=windows go build ./cmd/... ./internal/...` | PASS | Падений не было. |
| `node internal/ui/frontend/agents/preview_test.mjs` | PASS | 14 из 14. |

Волна пришла в рабочую копию уже зелёной: ни одна команда гейта не падала ни до, ни после интеграционного хвоста, так что чинить было нечего.

**Интеграционный хвост: лимиты `perekat.caps` в планировщике compute.**

- До: `internal/app` создавал менеджер через `compute.NewManager` без `SchedulerConfig`, то есть `MaxConcurrent = 0` (без ограничения). `perekat.caps` уже применялся для `MaxPacket` (link), `MaxStreams` и `StreamWindow` (`core/mux.go`), а `MaxTasks` не использовался нигде.
- После: `schedulerFromLimits(core.DefaultLimits())` в `internal/app/compute.go` переводит `MaxTasks` в `SchedulerConfig.MaxConcurrent`, и `app.go` передаёт это в `compute.NewManagerConfig`. Очередь, CPU и память остаются без предела: в caps для них нет измерения, и придумывать его не стали.
- Почему хватает локального предела: caps описывает то, что сторона может принять, поэтому для задачи, пришедшей от пира, действует предел получателя. Согласованный `min(local, remote)` не может быть больше локального, так что отдельный счётчик на каждого пира не нужен.
- Регрессии: `TestSchedulerFromLimits` (маппинг и отсутствие выдуманных полей) и `TestComputeSchedulerUsesCapsTaskLimit` (менеджер, собранный как в демоне, отдаёт лимит в планировщик).

**Коммиты:** `bafeac0` макросы, `e7b9e9d` batch/swarm (+ CLI), `d44eaa0` compute 2.0 и лимиты caps, `7d75dbd` локальный ИИ.

**Осталось:** пуш не выполнялся. Кэш результатов и лимиты по рецептам в демоне не включены (`Config.Cache` и `SchedulerConfig.Recipes` пусты): нужна политика размера и значения из настроек, а не константы.

---

## 11. Волна 4: результаты гейта

**Дата:** 2026-12-21. **Ветка:** `design/platform-expansion`. **Состояние:** гейт зелёный.

| Команда | Итог | Что было |
|---|---|---|
| `go vet ./internal/... ./cmd/...` | PASS | Падений не было, в том числе после интеграции команд в `main.go`. |
| `go test -race ./internal/... -count=1` | PASS | Падений не было; новые пакеты `capability`, `audit`, `doctor` и `settings` проходят под `-race`. |
| `go test -tags phone ./internal/...` | PASS | Падений не было. |
| `GOOS=windows go build ./cmd/... ./internal/...` | PASS | Падений не было (`space_other.go` закрывает doctor на Windows). |
| `node internal/ui/frontend/agents/preview_test.mjs` | PASS | 15 из 15, включая новый тест «audit filters mirror the CLI». |
| `go test -race ./cmd/... -count=1` (сверх гейта) | PASS | CLI-тесты token, audit, config, profile и doctor. |

Волна пришла в рабочую копию уже зелёной: ни одна команда гейта не падала, чинить было нечего.

**Интеграция: `cmd/perekat/main.go`.**

- Диспетчер получил `token`, `audit`, `config`, `profile` и `doctor`; usage перечисляет их и флаги doctor.
- `perekat doctor` без флагов идёт прежним путём: `doctorCommand` вызывает старую `doctor()` из `main.go` (демон, сокет, сеть, relay, пиры). Проверено запуском без демона: тот же вывод и тот же код 1. Флаги `--json`, `--fix`, `--check`, `--list` включают полный отчёт.
- Конфликтов объявлений нет: `doctor()` и `doctorEnv` различны; `printJSON` (mcp.go) и `writeJSON` (profile.go) различны; `captureStdout` объявлен только в `device_test.go`.

**Коммиты:** `f42ef41` capability-токены, `a8859f6` аудит-журнал, `ea75a07` doctor, `6e5bbf6` конфиг и профили, `d3cb344` интеграция.

**Осталось:** пуш не выполнялся. `capability.Guard` и `BrokerPolicy` готовы и покрыты тестами, но ещё не вставлены в путь MCP/демона: это следующая волна. UI не переделывался, только локальный фильтр журнала на Agents-странице.

---

## 12. Волна 5: результаты гейта

**Дата:** 2026-12-21. **Ветка:** `design/platform-expansion`. **Состояние:** гейт зелёный.

| Команда | Итог | Что было |
|---|---|---|
| `go vet ./internal/... ./cmd/...` | PASS | Падений не было. |
| `go test -race ./internal/... ./cmd/... -count=1` | PASS | Падений не было; `qa`, `core`, `screen` и `cmd/perekat` проходят под `-race`. |
| `go test -tags phone ./internal/...` | PASS | Падений не было, включая `adb`, `phone` и `phonehost`. |
| `GOOS=windows go build ./cmd/... ./internal/...` | PASS | Падений не было. |
| `node internal/ui/frontend/agents/preview_test.mjs` | PASS | 15 из 15. |
| `git status` | PASS | Дерево чисто после коммита документации. |

**Что починено (по корневой причине, с регрессией):**

1. `parseOASSE` (`internal/llm/openai.go`) получает `ctx`: при завершённом контексте возвращается обёртка `ctx.Err()`, а не `bad stream event: unexpected end of JSON input` от обрезанного события. Регрессия `TestOpenAISSEStalledReportsContext`.
2. `streamImpl.write` (`internal/stream/mux.go`): `abort` отменяет контекст и сигналит поток одновременно, и `select` мог выбрать `context canceled` вместо причины сброса от пира. Теперь возвращается сохранённый `resetErr` (`rate_limited`). Регрессии `TestStreamWritePrefersResetReason` и `TestMuxRateLimitedWriteReportsReason`.

**Числа:** бенчмарки, фаззинг, хаос и soak сведены в `docs/qa/mega-night-summary.md`; сырые отчёты перф-агентов лежат в `docs/perf/mega-night-bench.md`, стресс-агента — в `analysis/MEGA_W5_STRESS.md`.

**Коммиты:** `7823d19` транспорт (нулевое копирование), `84af690` экран, `b7b03fb` ФС/VFS, `19d331e` MCP-лимитер, `d1a57bc` аудит, `68bc2d4` QA stress/soak/фаззинг, `017856f` отмена SSE. В рабочей копии также лежали незакоммиченные CLI JSON (`0e1d49e`), автодополнение (`e620382`) и systemd unit (`b8575e6`) прошлых сессий; они прошли этот же гейт и закоммичены отдельными логичными коммитами.

**Осталось:** пуш не выполнялся; живой планшет не подключён (BLOCKED, см. сводку); цель фаззинга 10 минут на таргет не выдержана.
