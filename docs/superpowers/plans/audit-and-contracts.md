# Фаза 0: аудит и замороженные контракты

- **Дата:** 2026-12-14
- **База:** `design/platform-expansion` @ `be452ae`, рабочее дерево чистое.
- **Базовая линия:** `go test -race ./internal/... -count=1` — зелёный; `go vet ./internal/... ./cmd/...` — чисто; `GOOS=windows go build ./...` — собирается.
- **Источник задачи:** `~/Downloads/perekat-12h-master-prompt.md`.
- **Спеки:** `2026-12-10-platform-expansion-design.md`, `stream-task-design.md`, `mcp-clients.md`.

Статус раздела «Аудит»: ядро и его обвязка — готово; IPC/CLI, фронтенд, безопасность — дополняются.

---

## 1. Аудит: `internal/core`

Пакет `core` — 8 798 строк в 32 файлах. Ключевые факты и находки (с file:line):

### 1.1 Скрытая связанность
- Колбэки ядра в UI/IPC: `OnRefresh`, `OnReply`, `OnRestart` (`core.go:131-137`, вызовы `core.go:444-448`, `features.go:505`, `settings.go:185`).
- Глобальный хук буфера: `clipboard.OnImage` (`features.go:37`) захватывает `c`; второй `Core` в процессе молча его перекрывает.
- Прямой вызов `phonehost.Push` из обработчика пакета (`features.go:533`).
- Прямые OS-вызовы из пути пакета: `desktop.Notify/Open/Trash/Ring/Lock/...` (`features.go:118,292,466,502,510`, `share.go:123,144`, `fsjobs.go:348,375`, `files.go:349`, `router.go:35,50`, `sync.go:476`, `settings.go:99-100,161`), `input.*` (`core.go:600,639,642`, `sync.go:137`), `pointer.*` (`sync.go:241-258,263-264`).
- Пакетные мутабельные глобалы: `clipImage` (`features.go:76-79`), `thumbs` (`thumb.go:35`), `officeOnce/officePath/officeMu` (`preview.go:45-49`).
- `app.Extra` — глобал (`app/app.go:26`), за который конкурируют `phone.go`, `cmd/perekat-gui`, `cmd/perekat`.
- `ipc`/`netfs`/`phone`/GUI принимают `*core.Core` напрямую (`ipc/ipc.go:42`, `ipc/routes.go:28-333`, `netfs/netfs_linux.go:69,146`, `phone/phone.go:77-105`, `cmd/perekat-gui/main.go:45-49,117-188`).
- Цикла импортов нет: `core` не импортирует UI/IPC/app. Но `core → feature` (`caps.go:6`): контрактный пакет не должен начать зависеть от ядра.

### 1.2 Порядок блокировок (не документирован, держится соглашением)
Наблюдаемые вложенности: `c.mu → settingsMu`, `c.mu → trust.mu`, `c.mu → kvm`, `injectMu → kvm`, `relayMu → c.mu`, `mirrorMu → settingsMu`.
Ловушка: `mirrorMu → settingsMu` (`mainsync.go:287` → `settings.go:224-232`); будущий обратный путь даст дедлок.

### 1.3 Горутины без владельца
У `Core` нет waitgroup и отмены для своих горутин; `Close` (`settings.go:264-283`) не дожидается их. `app.go:93-98` запускает шесть `go c.Run...`, а `app.go:127-131` ждёт только сервисные горутины; при shutdown `c.Close()` (`app.go:90`) может выполниться, пока фоновые циклы ещё трогают `c`.

### 1.4 Дублирование
1. Выбор свободного имени — 4 реализации: `uniquePath` (`files.go:402-413`, TOCTOU), `claim` (`share.go:190-214`, единственная атомарная: `O_EXCL`+`Rename`), `moveTo` (`files.go:416-433`), unique-ветки `mkdir/create` (`files.go:289-306`).
2. Приём payload в файл — 3: `download` (`share.go:148-168`, crash-safe), `acceptFile` (`fsjobs.go:208-221`, truncate на месте), recv-ветка `streamContent` (`fsjobs.go:239-247`).
3. Отправка payload — 3: `sendFileAs` (`share.go:241-285`), `offerFile` (`fsjobs.go:180-205`), send-ветка `streamContent` (`fsjobs.go:248-290`).
4. Проверка путей: `within` (`files.go:396`) + повторные `Clean/IsAbs` (`files.go:234-240,583-586`); `safeName` как санитайзер и валидатор (`share.go:172`, `fsjobs.go:318,366`, `shares.go:58`).
5. Учёт прогресса: `counter` (`share.go:92-102`) против `t.done.Add` (`fsjobs.go:311,327`).
6. Резолв устройства: `deviceName` (`fsjobs.go:19-27`) против `find`/`pairedLink` (`core.go:740-792`).
7. Применение буфера: `UseClip` (`cliphistory.go:113-124`) дублирует `localClipboard` (`features.go:49-72`).
8. Две модели песочницы: `allowed` в `serveFS` (`files.go:202-205`) против `protected` (`files.go:382-393`).

### 1.5 Гонки, зависания, утечки (сводно)
- **Песочница только лексическая:** `allowed` (`files.go:202-205`) не резолвит симлинки, а потребители их разыменовывают (`files.go:502,587,608`) → симлинк из шары/превью достаёт до всей ФС.
- `share.create/remove` (`files.go:220-224`) доступны любому сопряжённому пиру даже при выключенном доступе к файлам, мутируют настройки и обходят `protected`.
- `protected` проверяется после `write/truncate/recv/copy` (`files.go:310-345`) и не проверяется для `mkdir/create` (`files.go:288-307`).
- Без ограничений: горутина на каждый FS-запрос (`files.go:181-191`), `pasteOne` (`fsjobs.go:64-69`), `FSOpen` (`fsjobs.go:367-377`); `fsPending` до 30 минут (`files.go:139-145`).
- `acceptFile`/`streamContent` обнуляют приёмник до передачи (`fsjobs.go:212,239`) — неудачная передача уничтожает старый файл.
- `streamContent` безусловно ждёт отправителя (`fsjobs.go:287`); `FetchPayload(context.Background())` (`share.go:160`, `fsjobs.go:216,243`) не отменяется при обрыве link.
- `Remote` держит глобальный `c.mu`, запуская захват ввода (`core.go:639-647`).
- Запись настроек: каждый писатель маршалит под `settingsMu`, разблокирует и делает `os.WriteFile` (`sync.go:69-78`, `mainsync.go:67-87,184-215`, `shares.go:95-106`, `settings.go:134-158`) → две записи могут перемешаться; нет temp+rename+fsync, в отличие от trust store (`trust/store.go:94-98`).
- Ошибки записи глотаются (`mainsync.go:208,76,312`, `cliphistory.go:57-58`); `loadSettings` игнорирует ошибку JSON (`settings.go:80-83`).
- `mainForUI`/`transportForUI` читают `c.stored` без `settingsMu` (`mainsync.go:40-45,159-164`).
- `onReply` в GUI — несинхронизированный глобал (`cmd/perekat-gui/main.go:235,244,343`).
- `PeerCaps` согласуется (`caps.go:151-178`), но `Supports` нигде в продакшене не вызывается; `LocalCapabilities` захардкожены (`caps.go:68-75`) и не связаны с `feature.Registry.Capabilities()`.
- `handleNotifyReply` без link (`features.go:530-534`, `router.go:52-54`): любой сопряжённый пир может прислать reply без привязки к телефону-владельцу уведомления.
- Синхронные OS-вызовы в `readLoop`: `handlePing`, `handleNotification`, `clipboard.Set`, текстовый `handleShare`, `warpToEdge` (`features.go:292,510,153`, `share.go:123`, `sync.go:232`) — медленный `notify-send`/`xclip` стопорит все пакеты link.

### 1.6 Что блокирует переход на `feature.Module` + `event.Bus`
Пакеты ядра существуют, но не подключены: `feature.NewRegistry()` только в тестах, `event.New()` нигде, `stream`/`task` (2 305 строк) не используются `core`, а `feature.TaskManager`/`StreamManager` пустые (`feature/feature.go:133-134`).

Структурные блокеры:
1. `feature.Packet` узок (`feature/feature.go:43-50`): нет `*link.Link`, сертификата пира, полной идентичности/caps, `PayloadTransferInfo`.
2. `DeviceView` только читает (`feature.go:110-116`), а модулям нужно писать состояние устройства.
3. `Host` не покрывает сервисы (clipboard, injector/pointer, desktop, trust, discovery, relay, dialogs) и семантические настройки.
4. `event.Bus` не совпадает со спекой: сейчас name/type-callback без буферов и счётчика dropped (`event/event.go:41-92`) против топиков с буфером 256 и `Dropped(topic)` (`platform-expansion-design.md:179-201`). `Core` не публикует события вообще.
5. Две модели устройств: `core.DeviceInfo` (`core.go:64-100`) и `feature.DeviceInfo` (`feature.go:101-108`); `core.PeerCaps` и `feature.Peer.Features`; конверсий нет.
6. Обработчики — методы `*Core` с приватным состоянием; нет ни одного struct-модуля и адаптера Host.

### 1.7 Лёгкие к извлечению и запутанные фичи
- **Лёгкие:** ping, ring, lock (`features.go:283-314,381-390`, `router.go:32-36,48-51`); battery (`features.go:316-360`); commands (`features.go:172-279`); clipboard+history (`features.go:24-166`, `cliphistory.go`); notifications/reply (`features.go:392-535`) после выноса `phonehost/desktop/OnReply` за Host; caps (`caps.go`) после того, как `Packet` понесёт идентичность пира.
- **Запутанные:** `files.go`+`fsjobs.go`+`share.go` (payload, `fsPending`, transfers, настройки, desktop, trust; используется `netfs` и `ipc`), `sync.go` KVM (injector, pointer, глобалы), `core.go` pairing/attach/readLoop (это ядро, остаётся), `settings.go`, `mainsync.go`, `relay.go`.

---

## 2. Замороженные контракты (предложение; фиксируются до первой миграции)

> Правило: интерфейсы ниже фиксируются в этой задаче и дальше меняются только осознанным решением с записью в ledger.

### 2.1 `event`
Расхождение спеки и реализации надо решить **до** подписки модулей. Предложение: оставить текущий callback-API (прост, без горутин на подписчика) и добавить то, чего спеке действительно важно: стабильные имена топиков как константы, счётчик dropped для медленных подписчиков и публикацию фактов из ядра. Если нужен канальный API из спеки (`Subscribe(topics...) <-chan Envelope`), это делается совместимой надстройкой над текущим.

Топики (имена замораживаются): `device.connected`, `device.disconnected`, `device.paired`, `device.unpaired`, `link.closed`, `settings.changed`, `task.state`, `stream.closed`, `compute.advertised`, `approval.requested`, `approval.decided`.

### 2.2 `feature.Packet`
Расширить, сохранив текущие поля:
```go
type Packet struct {
    Type        string
    DeviceID    string
    Body        json.RawMessage
    PayloadSize int64
    Port        int
    Peer        Peer      // идентичность + negotiated Features
    Link        LinkHandle // ответ на том же link
    Payload     *PayloadTransferInfo
}
```
`LinkHandle` (минимальный, реализуется адаптером над `*link.Link`): `Send(packetType string, body any) error`, `DeviceID() string`, `IsRelay() bool`. Полный `*link.Link` в контракт не протаскиваем, иначе `feature` начнёт зависеть от транспорта.

### 2.3 `feature.DeviceView`
```go
type DeviceView interface {
    List() []DeviceInfo
    Get(id string) (DeviceInfo, bool)
    Paired(id string) bool
    Update(id string, fn func(*DeviceInfo)) bool
}
```
Мутации — через `Update` под одним локом, чтобы модули не копировали поля устройств.

### 2.4 `feature.Host`
Минимум, который нужен первым модулям (battery/ping/lock/commands/clipboard/notifications):
```go
type Host interface {
    Log() *slog.Logger
    Events() *event.Bus
    Settings() Store
    Router() Router
    Devices() DeviceView
    Send(deviceID, packetType string, body any) error
    Tasks() *task.Registry
    Streams() StreamManager
    DataDir() string

    Clipboard() Clipboard
    Desktop() Desktop
    Trust() TrustView
}
```
`Clipboard` (`Get/Set/History`), `Desktop` (`Notify/Open/Ring/Lock`), `TrustView` (`Paired(id) bool`) реализуются адаптерами в `app`, а не модулями. `Tasks()` заменить пустой placeholder на `*task.Registry`; `Streams()` оставить интерфейсом до подключения мукса к демону.

### 2.5 `core.DeviceInfo` → `feature.DeviceInfo`
Оставить `feature.DeviceInfo` как каноническую модель, `core.DeviceInfo` сделать alias/конверсией; удалить дубль.

### 2.6 `stream`/`task`
`stream.Config` (`stream/stream.go:57-74`) и `task.Registry` (`task/registry.go:16-59`) уже конкретны; замораживаются как транспорт для `compute`/`mcp`. Перед подключением к демону нужен только адаптер `Link` (уже есть: `stream.Link`).

---

## 3. Очередь работ (порядок зависимостей)

Фаза 1 (ядро/IPC) идёт первой, потому что всё остальное зависит от контрактов и settings/event.

1. `internal/router.Table` + перенос таблицы из `core/router.go` (механика, покрыта `routing_test.go`).
2. Единый владелец настроек с одним локом и atomic temp+rename+fsync; убрать несинхронизированные чтения.
3. `event.Bus` в `Core`: публикация фактов из `attach`, очистки `readLoop`, `handlePair`, `remember`, `forget`, писателей настроек.
4. `feature.Registry` в `app.run` + `Host`-адаптер над `Core`; пилот `battery`.
5. Малые модули: ping/ring/lock, commands, notifications/reply.
6. Clipboard-модуль + история + `Core.SetClip`/`POST /clipboard`.
7. Shares-модуль.
8. Files/transfers: сначала единый sandboxed VFS (резолв симлинков, один аудит), затем разделение server/client/queue и унификация payload-путей; `netfs`/`ipc` переводятся на интерфейс в том же изменении.
9. Input/KVM-модуль.
10. Main/transport/mirror + relay/discovery/netfs как Host-сервисы.
11. Подключение `stream`/`task` к `readLoop`, затем `compute`/`mcp`.

---

## 4. Аудит: `internal/ipc` и `cmd/perekat`

Файлы: `ipc/ipc.go` 438, `ipc/routes.go` 333, `ipc/ipc_test.go` 403, `ipc/ipc_serve_test.go` 261, `cmd/perekat/main.go` 361, `app/app.go` 136.
Замечание: спека писалась против `0139d3f`; на `be452ae` `ipc.go` уже 438 строк, а `feature/event/stream/task` существуют. Планировать надо по текущему дереву.

### 4.1 Маршруты
42 маршрута в шести группах (`routes.go:28-37`, `:48-332`) + два только в HTTP-режиме: `POST /api/upload` и статический `GET /` (`ipc.go:110-119`). `feature.Route` и валидация дублей уже есть (`feature/feature.go:162-172`, `feature/registry.go:118-135`), но `ipc` держит собственный unexported `route` (`routes.go:20-25`), а `app.go` не использует реестр. Дубликат маршрута сейчас ловится только тестом (`ipc_test.go:107-120`), не при старте.

### 4.2 Сокет
`$XDG_RUNTIME_DIR/perekat.sock` иначе `<identity.Dir()>/perekat.sock` (`ipc.go:30-39`); `chmod 0600` после `Listen` (`ipc.go:52-60`); lifecycle check-then-act `Dial → Remove → Listen → defer Remove` (`ipc.go:47-56`) — два демона могут удалить сокет друг друга, а deferred `Remove` снесёт сокет преемника. Путь зависит от окружения, не от cwd: MCP-клиент с минимальным env не найдёт демон. Нет проверки лимита длины пути (~108 байт) и peer-credentials (`SO_PEERCRED`).

### 4.3 Модель ошибок
- Почти всё — `http.Error(..., 400)` открытым текстом (`routes.go:43,63,130,142,148,155,195,214,241,253,268`); JSON-конверта ошибки и кодов нет. Несуществующее устройство, отказ прав, битое тело и неудачная файловая операция неразличимы.
- Часть обработчиков глотает ошибки (`routes.go:81-83,114-116,217-222`).
- JSON-ответы без `Content-Type` и без проверки ошибки энкодера (`routes.go:50-52,53-59,107-109,209-211,271-273`).
- Клиент `callBody` (`ipc.go:412-438`) теряет статус-код и считает успехом только 200 → будущий `POST /clipboard` с `204` (требование спеки §7.2) вернёт пустую ошибку. `QR` (`ipc.go:272-279`) не проверяет статус вовсе.
- Нет таймаута/контекста у `http.Client` (`ipc.go:186-193`) → зависший демон вешает tool call; Codex ждёт 10 с, остальные могут висеть дольше (`mcp-clients.md` §3).

### 4.4 Безопасность IPC
- Единственная авторизация — права на сокет `0600` (`ipc.go:57`): любой процесс того же UID получает полную власть пользователя. Для MCP это значит, что broker не может делегировать авторизацию демону.
- `device=self` обходит `fileAccess` и ограничения шары (`files.go:104-106,196-202`): инструмент, пересылающий произвольные `device`+`path`, равен полному доступу к ФС.
- HTTP-режим: один случайный токен на старт (`cmd/perekat/main.go:118-127`), сравнение за постоянное время (`ipc.go:104,111`); токен в query для `/api/fs/*` и `/api/qr` (`ipc.go:98-103`) утекает в историю/логи/реферер; без TLS; без ротации, rate limit, Origin-проверки. `POST /api/upload` только с header-токеном (`ipc.go:110-118`).
- Multpart-загрузки без лимита размера (`ipc.go:134-174`).

### 4.5 CLI
Один плоский switch (`cmd/perekat/main.go:63-96`), usage-строка (`:30-55`), `phone` скрыт (`:68-70`), nested switch у `relay` (`:299-344`), `flag.ExitOnError` у `daemon`/`phone` (`:104,347`). `mcp` вписывается как отдельный case с делегированием в `mcpCommand()`:
- не стартовать демон и не печатать URL (`daemon -web` печатает в **stdout**, `main.go:127` — в `mcp` это недопустимо);
- весь stdout — только NDJSON JSON-RPC, логи в stderr (slog уже в stderr, `main.go:113`);
- короткий deadline к демону, чистый выход по EOF stdin;
- не читать stdin (никаких `relay setup`-подобных путей);
- не резолвить относительные пути от cwd.

### 4.6 Задачи по IPC (порядок)
1. **Характеризационный снимок** маршрутов: `internal/ipc/testdata/routes.golden`, отсортированные `METHOD pattern`, тест с `-update`.
2. **Конверт ошибок + клиент:** `APIError{Status, Code, Message}`, `WriteError`, любой 2xx (включая 204) = успех, JSON `Content-Type`, `QR` проверяет статус, `Client.Call(ctx, ...)` с таймаутом, сохранение plain-text fallback для старого демона.
3. **`ipc.Server`:** `New()`, `Handle(method, pattern, h)`, `Routes()`, `Handler()`, `Serve(ctx, c)`; `Handler(c)`/`Serve` остаются совместимыми обёртками; валидация дублей переносится в `Handle`; `ServeHTTP` использует тот же `Server`.
4. **Адаптер модульных маршрутов:** `app.go` регистрирует `reg.Routes()` в `Server`; при необходимости `feature.RouteRegistrar`/`LocalAPI()` в `Host`, но не импорт `ipc` модулями.
5. **Закалка сокета:** приватный каталог/лок-файл, удаление только своего сокета (сравнение dev/ino), внятная ошибка на длинный путь, peer-credentials на Linux.
6. **MCP-скелет:** `internal/mcp` + `perekat mcp` (см. контракты `feature`/`ipc`).
7. **Read-only MCP tools:** нужен типизированный `Client.ReadFile(ctx, device, path, maxBytes)` поверх `GET /fs/raw` с ограниченным чтением (сейчас `Files()` требует `http.Request`/`ResponseWriter`, `ipc.go:312-334`).
8. **`POST /clipboard` + `Core.SetClip`:** `204`, без обратной пересылки пирам; клиент `SetClip`.
9. **Permission broker + аудит + write tools:** проверка пути через `EvalSymlinks` ближайшего существующего предка и `O_NOFOLLOW`, не через лексический `within`.
10. **Закалка path-containment в core** (независимо, security-critical): единый резолвер для `allowed`/`inShare`/`previewDir`/`protected`; тесты с симлинком внутри шары на `$HOME` для чтения и записи.

## 5. Аудит: `internal/ui/frontend`

Файлы: `index.html` 62, `api.js` 94, `i18n.js` 596, `viewers.js` 200, `files.js` 1430, `pad.js` 150, `sync.js` 132, `clip.js` 112, `app.js` 745, `style.css` 765; `ui.go` 19, `ui_test.go` 44.

### 5.1 Критичное
1. **Нет системы модулей:** 8 классических `<script>` (`index.html:53-60`) делят одну глобальную область с **144 top-level объявлениями**. `app.js` объявляет примитивы (`h`, `$`, `toast`, `api`, `state`, `view`, `narrow`), но грузится **последним** (`index.html:60`) — работает только потому, что вызовы происходят позже, в рантайме.
2. **Брейкпоинт 720 px недостижим в окне GUI:** Wails `MinWidth: 760` (`cmd/perekat-gui/main.go:331`) против `@media (max-width: 720px)` (`style.css:710`) и `app.js:83`. В диапазоне 760–980 px файловый менеджер фактически непригоден: при 760 px на имя файла остаётся ≈6 px, тулбар ~450 px не влезает в 292 px панели и не переносится (расчёт по `style.css:69,148,428,465,468,506`).
3. **Нет SSE/WebSocket/EventSource** нигде в Go/JS (проверено grep): UI только опрашивает, `setInterval(refresh, 500)` (`app.js:744`); `api.State()` в web-режиме делает 5 GET на тик (`api.js:36`) → 10 запросов/с на телефоне.
4. **`/ui` уже занят** сохранённым JSON файлового менеджера (`routes.go:259-270`, `files.js:103-120`), а спека §8 step 14 хочет агрегированный UI-manifest на `/ui` — коллизию нужно проектировать заранее.
5. **`api.js` — неполный контракт:** `files.js` вызывает `api.FSUpload` (`files.js:503`) и `api.FSUploadPaths` (`files.js:741`), которых нет в `httpApi()`. Сегодня спасают guard'ы `!api.web`/`window.runtime`, но ничто это не гарантирует.
6. **Нет JS-тестов:** `ui_test.go:8-44` только проверяет embed и наличие `index.html`/`style.css`.
7. **Ресайз через брейкпоинт не перерисовывает:** `narrow`/`coarse` — `matchMedia` без `change`-листенера (`app.js:83`, `files.js:11`).
8. **Страница устройств пересобирается на каждое изменение состояния** (`app.js:664-687`) — при передаче файла раз в полсекунды теряются фокус, скролл и выделение.

### 5.2 Связанность
Общие символы через границы файлов: `h` (`app.js:66`) используют `files.js` ≈87 раз, `sync.js` ≈31, `pad.js` ≈22, `clip.js` ≈19; `t` (`i18n.js:593`) — ≈90 в `app.js`, 63 в `files.js`; `api`, `state`, `view`, `toast`, `run`, `icon`, `$`; `SELF` (`files.js:10`) читается из `app.js:671-672,720,743`; `files.js` пишет в `view` напрямую (`files.js:239-241,362-363`). Затенения: `clip`, `run`, `act`, `shown` объявлены и глобально, и локально (`files.js:464,1236`, `clip.js:4,19,21`).

Варианты разбиения без сборки:
- **A (низкий риск):** больше `<script>` + один namespace-объект на файл (`window.FM = (() => {...})()`).
- **B:** нативные ES modules (`type="module"`) — снимает проблему порядка, но требует явных импортов и MIME `text/javascript` (на Windows Go `mime.TypeByExtension(".js")` может отдать `text/plain` из реестра).
- **C:** manifest-driven панели `UIProvider` поверх A/B + sandboxed iframe для чужих `Entry`.

### 5.3 CSS и адаптивность
- Единственный брейкпоинт 720 px (`style.css:710`); JS зеркалит его (`app.js:83`) и pointer-query (`files.js:11`).
- Дубли/конфликты: `.code` — два разных компонента (`:247-251` код сопряжения и `:618` контейнер просмотрщика); повторные `.switch:checked::after` (`:329-330`), `.file-row` (`:219,:734`), `.button` (`:214,:268,:730`), `.fm-row`/`.fm-head` (`:506-507,:511,:754-755`), `.md` (`:616,:625`).
- Мёртвый CSS от старого списка файлов: `.path`, `.toolbar`, `.files`, `.file-row`, `.file-icon`, `.file-name`, `.file-meta`, `.file-actions`, `input.file-rename` (`:212-237`) — классов нет в JS/HTML.
- Только 13 custom properties (`:1-16`), дальше хардкод: `#6b727a` ×4, `#555c63` ×3, 7 значений радиусов, z-index литералами 50/60/65/70 (у `#toasts` и `#remote` z-index нет → тосты под меню/превью).
- Touch targets: `.icon-button` 32×32 (`:99-100`), 40 только ≤720 (`:731`); правила `@media (pointer: coarse)` нет.
- Планшет 768–1024 px получает десктопный layout с сайдбаром 264 px и places 204 px, хотя указатель coarse; split-view отключается только при `narrow.matches` (`files.js:1274`).
- Телефон ≤720: `.fm-status` с nowrap и до 7 кнопок (`:555-557`) вылезает по горизонтали на 360 px.
- PDF-страницы считаются один раз (`viewers.js:168`) и не пересчитываются при повороте/ресайзе.

### 5.4 i18n
RU и EN по 284 ключа, наборы идентичны. Мёртвые ключи: `backToDevice`, `confirmDelete`, `hidden`, `language`, `moveHint`, `moved`, `renamed`. Хардкод: `"Русский"/"English"` (`app.js:564`), `" · KDE Connect"` (`app.js:143`), `"Esc"/"Tab"` (`pad.js:145`), заголовок «Перекат» (`index.html:6`). `t()` подставляет только однозначные `{0}`, отсутствующий аргумент даёт `undefined` (`i18n.js:595`).

### 5.5 Точки расширения
Панель «Агенты/MCP» сегодня потребует правок в четырёх местах: кнопка в сайдбаре (`index.html:30-36`, `app.js:165-173,720-723`), маршрут в `show()` (`app.js:627-662`) и `render()` (`:664-687`), методы в `httpApi()` (`api.js:32-93`) и `App`/`State` (`cmd/perekat-gui/main.go:42-85`), группы маршрутов в `routes.go`.
Approvals: единственный блокирующий диалог — `ask()` (`files.js:163-200`), завязанный на fm; его нужно вынести в общий примитив. Уведомления: `toast()` (`app.js:107-112`), `run()` (`:115-124`), `state.notes` (`app.js:307-337`), overlay `#remote` (`:679-686`). SSE/EventSource нет; для `ask`-approval ближе long-poll `POST /mcp/confirm` (спека §7.3), чем SSE.

### 5.6 Задачи по фронтенду (порядок)
1. **Guard-тесты в `ui_test.go`:** каждый `<script src>`/`<link href>` существует в `Assets()`; наборы ключей RU/EN совпадают; по возможности `node --check` для каждого `.js`.
2. **Починить адаптивность до разбиения:** поднять брейкпоинт (900/1024), `matchMedia` change-листенеры, сворачивать `.fm-places` в среднем диапазоне, перенос `.fm-bar`, ellipsis для `.fm-status-text`.
3. **`core/dom.js`:** `h`, `$`, `icon(s)`, `toast`, `formatSize`, `formatKey`; грузить первым.
4. **`core/state.js`:** `state`, `view`, `narrow`, `colors`, `tinted`, `refresh`; `render` остаётся в `app.js`.
5. **`setLanguage(code)`** в `i18n.js` вместо трёх прямых присваиваний (`app.js:458,728,737`).
6. **Разбить `viewers.js`** (лист, зависит только от `h`, `t`, `api`, `formatSize`).
7. **Разбить `files.js`** в порядке: `fm/state.js`+`fm/paths.js` → `dialogs` → `selection` → `nav` → `tabs` → `draw` → `actions` → `menus` → `drag` → `preview` → `index`. Только перенос кода, без смены поведения; имена пока глобальные.
8. **Вынести views из `app.js`:** `pad`, `sync`, `clip`, `relay`, `settings`, `device`, `sidebar`; `app.js` ≈150 строк.
9. **Реестр views** вместо `if/else if` в `show()` (`app.js:627-662`) + пустая запись `agents`.
10. **ES modules или IIFE-namespace** (после разбиения); явные `window.show`, `window.perekatBack` (`app.js:706`, `main.go:346`, `tray_linux.go:35`, `MainActivity.java:164`).
11. **CSS:** токены (`--fm-muted`, `--fm-dim`, `--z-*`, `--radius-*`, `--touch`), удалить мёртвые правила (`:212-237`), разделить `.code` и `.code-view`.
12. **Approvals/event plumbing:** `POST /mcp/confirm` long-poll, общий `dialog()` из `ask()`, очередь approvals в state (`main.go:64`, `api.js:36`), SSE или long-poll в `api.js`.

Критично: не начинать с ES modules — 144 глобала и намеренная инверсия `app.js`-последним дадут огромный механический дифф без тестов. Сначала п.1-9, конвертация последней. Самый быстрый видимый выигрыш — п.2.

## 6. Аудит безопасности

Статический разбор (без запуска эксплойтов). Шкала: critical = компрометация хоста до сопряжения; high = пересечение границы с полной потерей данных/контроля или утечка секретов; medium = пересечение при предусловии или надёжный DoS; low = закалка/утечка информации.

### 6.0 Модель доверия по факту
Единственная граница авторизации — сопряжение. После него пир по умолчанию получает доступ ко всей ФС на чтение/запись/удаление (`FileAccess` по умолчанию **включён**, `settings.go:95,212-216`), инъекцию клавиатуры/мыши, запуск всех команд из `commands.json`, буфер, уведомления, блокировку экрана и изменение настроек. Подтверждений по фичам, scopes, песочницы и аудита в коде нет; `files.go:21-23` это прямо признаёт. До сопряжения идентичность — TOFU по неподписанному UDP-анонсу и TLS-сертификату с единственной проверкой `CN == DeviceID` (`link.go:159-161`); ключ сопряжения показывается, но никогда не требуется как ввод.

### 6.1 Критичные и высокие находки
- **F1.1 (HIGH) `allowed()` только лексический:** нет `EvalSymlinks`/`O_NOFOLLOW` (`files.go:202-205,234,396-399`; grep по репо пуст). Симлинк внутри шары на `~/.ssh` отдаёт приватный ключ при `read`, а также `write/truncate/recv`. Спека требует обратного (`platform-expansion-design.md:367,437`).
- **F1.2 (HIGH) Деструктивные операции через симлинки, `protected()` лексический:** `purge` → `os.RemoveAll`, `rename` → `os.Rename` (`files.go:343-377,382-393`); `write/truncate/recv` стоят **до** проверки `protected` (`:314-327` против `:343`).
- **F1.3 (HIGH) Имена из удалённого листинга склеиваются в локальные пути:** `pasteOne`/`walk` (`fsjobs.go:100-116,128-157`) не валидируют `child.Name`; при `dst=self` `trusted=true` отключает все проверки (`files.go:104-111,196-202`). Пир может записать `~/.config/autostart/evil.desktop`.
- **F2.1 (HIGH) Инъекция ввода не гейтится настройкой `InputOn`:** `handleInput` (`core.go:568-582`) сразу инжектит; `sync.go:123-154` только сохраняет настройку, а KVM `config` (`sync.go:202-208`) позволяет пиру включить ввод и назначить себя главным. Это выполнение кода от имени пользователя без подтверждения.
- **F3.1 (HIGH) Сопряжение принимает любой сертификат для DeviceID, ключ никогда не проверяется кодом:** `attach` отвергает чужой сертификат только для уже сопряжённого (`core.go:242`), `handlePair` принимает по `pairRequested` (`:375-380`), `remember` сохраняет текущий сертификат (`:415-421`). Атакующий в LAN объявляется чужим DeviceID и получает полный доступ.
- **F3.3 (HIGH) `deploy` молча принимает неизвестные SSH host keys и падает в `InsecureIgnoreHostKey`** (`deploy/deploy.go:191-207`), при этом передаёт sudo-пароль (`:233-239`). MITM получает root-пароль.
- **F6.1 (HIGH) Буфер обмена и история хранят секреты:** фильтрация только эвристическая (KDE hint на Wayland, Windows-формат), история в открытом `clipboard.json` (0600, 100 записей) рассылается всем сопряжённым, текст через `share.request` обходит `ClipboardOff` (`cliphistory.go:15-59`, `features.go:49-72,122-138`, `share.go:120-123`).

### 6.2 Средние и низкие (сводно)
- **Пути:** TOCTOU между проверкой и использованием (`files.go:238-240` против `:310-377`); `previewDir` — безусловная зона чтения/записи (`files.go:204,219`, `preview.go:35-43`); `share.create/remove` обходят гейт доступа к файлам (`files.go:220-224`, `shares.go:54-93`); утечка путей шар при выключенном доступе (`files.go:209-214`); архивная распаковка без симлинк-политики и теста (`fsextra.go:180-186,230-235,257-259`).
- **Команды/ввод:** любой пир запускает локальные команды и получает их полные строки (`features.go:199-238`); неограниченные `wtype`-процессы с текстом до 32 MiB (`input_linux.go:181-184`); опции `notify-send` из полей пира (`desktop_linux.go:27-29`); открытие произвольных http(s) URL (`share.go:124-128`).
- **Доверие/релей:** pair-запрос от сопряжённого устройства разжалует его до решения пользователя (`core.go:386-392`); единый статический ключ релея, любой держатель может выдать себя за любой DeviceID и вытеснить канал (`relay/server.go:62-99,145-191`); join-код с ключом в URL (`relay/proto.go:45-49`); нет отзыва/срока в trust store (`trust/store.go:66-69`); невалидируемые `DeviceName/DeviceType` (`protocol/packet.go:154-169`).
- **IPC:** сокет даёт весь API любому процессу того же UID, broker отсутствует (`ipc/ipc.go:42-71`) — для будущего MCP это прямая дыра; токен в query и bind на любой адрес (`ipc.go:97-108`, `cmd/perekat/main.go:117-129`); нет лимита загрузок (`ipc.go:134-174`); `/fs/raw` отдаёт произвольные файлы (`routes.go:160-167`); нет снимка маршрутов (F4.5).
- **Ресурсы:** горутина на каждый FS-запрос + 32 MiB тела (`files.go:175-192`); неограниченный рекурсивный `walk` (`fsjobs.go:99-116`); `sharedStrings.xml` без лимита (`office.go:210-243`); уведомления до 32 MiB × 60 (`features.go:441-481`); payload без лимита размера и deadline (`share.go:148-168`, `link/payload.go:78-109`); payload-листенер на всех интерфейсах (`link/payload.go:35-50`); флуд до аутентификации (`core.go:180-205`); согласованные `Limits` не применяются (`caps.go:22-30` против `link.go:27,238-260`); `stream.Mux`: синхронный `Authorize` в readLoop (`stream/mux.go:373-379`), `IdleTimeout=0` (`stream.go:67-73`), нет token bucket на open (`mux.go:397-404`).
- **Секреты:** история буфера доступна через IPC и веб-UI (`routes.go:209-222`); неограниченное чтение Windows-clipboard (`clipboard_windows.go:94-99`); join-код релея в статусе (`core/relay.go:154-161`); команды с секретами уходят пирам (`features.go:199-210`).

### 6.3 Что покрыто тестами и что нет
Покрыто: link handshake/cert mismatch/oversized пакеты (`link_test.go:124-549`), payload pinning (`payload_test.go:52-110`), `within`/`safeName`/`claim`/trust `Matches` (`helpers_test.go:14`, `share_test.go:9`, `trust/store_test.go:61-68`), pairing state machine (`pairing_test.go:103-321`), дроп непарных пакетов (`routing_test.go:189`), stream frame/mux (`stream/frame_test.go`, `mux_test.go:359-735`), IPC token (`ipc_serve_test.go:21-134`), relay (`relay/server_client_test.go:126-344`), архивный happy path (`files_test.go:307-401`).

Не покрыто (важное): **ноль** тестов `serveFS` в недоверенном режиме; нет симлинк-escape теста (единственный симлинк-тест подтверждает сохранение ссылок, `helpers_test.go:150-170`); нет вредоносного листинга в `pasteOne/walk`; нет zip-slip/zip-bomb; нет проверок `ClipboardOff`/`InputOn`/KVM-config; нет гонки pair-запросов; нет тестов `netfs`; нет злонамеренных клиентов релея; деплой-тест кодифицирует небезопасное поведение (`deploy_test.go:86-91`); нет снимка IPC-маршрутов и теста прав сокета; нет TOCTOU-теста.

### 6.4 Приоритетные фиксы до платформенного рефакторинга
1. **Резолвер путей** на все операции (F1.1–F1.5): абсолютный путь, отказ NUL, `EvalSymlinks` ближайшего существующего предка, проверка вхождения в разрешённый корень, `openat2(RESOLVE_BENEATH|RESOLVE_NO_MAGICLINKS)`/dir-fd + `O_NOFOLLOW` для последнего компонента (Windows: reparse points). Одинаково для шары, `previewDir`, `acceptFile`, `replace/rename/purge`, распаковки. Не доверять путям `SelfDevice`, собранным из удалённых данных.
2. **Санитайз имён от пира** (F1.3, F5.2): отклонять пустые, `.`, `..`, разделители, длинные имена; лимиты глубины/элементов/байт; visited set.
3. **Явная per-peer политика** (F2.1, F2.2, обход `ClipboardOff`, KVM config): проверять `InputOn`/активную сессию, `ClipboardOff`, требовать локального решения для `runcommand`; запретить KVM/main писать локальные настройки; default-deny для новых типов.
4. **Сопряжение** (F3.1–F3.2): требовать показанный ключ как явный аргумент/поле, пинить сертификат на момент запроса, отвергать pair-пакеты с несовпадающим сертификатом, не `forget` при входящем запросе.
5. **Лимиты ресурсов** (F5.1–F5.9): семафор и rate limit FS; капы уведомлений/команд/sharedStrings; `payloadSize` и idle deadline; кап handshake; применять `Limits`; для stream вынести `Authorize/OnOpen` из readLoop, включить `IdleTimeout`, token bucket.
6. **Закрыть разрыв IPC/MCP** (F4.1–F4.5): broker до `perekat mcp`; `-web` по умолчанию loopback; не принимать токен в query; лимит загрузок; снимок маршрутов.
7. **Секреты** (F6.1–F6.5): opt-in синхронизация буфера на пира, короткое хранение/шифрование истории, фильтр секретов, не хранить текст `share.request` без разрешения, редактировать join-коды, документировать «сопряжение = полный доступ».
8. **Релей/доверие** (F3.3–F3.6): строгая проверка host keys, per-device credentials и ротация ключей, метаданные/отзыв в trust store.
9. **Регрессионные тесты §6.3** до рефакторинга, чтобы миграция не ослабила границу молча.

### 6.5 Решение по порядку работ
Секурити-фиксы 1–2 (резолвер путей и санитайз имён) входят в Фазу 1 как единый sandboxed VFS: это ровно задача 3 мастер-плана («выделить единый sandboxed VFS-слой»). Фиксы 3–6 (политика пира, pairing, лимиты, IPC/broker) идут перед подключением `stream/compute/mcp`, иначе новые фичи умножат достижимую поверхность атаки.
