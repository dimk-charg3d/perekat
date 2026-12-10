# Perekat: платформенное расширение

- **Статус:** design spec; направление согласовано на четырёхчастном ревью.
- **Дата:** 2026-12-10.
- **Репозиторий:** `github.com/charg3d/perekat` (`go.mod:1`), Go 1.27.0 (`go.mod:3`), HEAD `0139d3f`, рабочее дерево чистое.
- **Лицензия:** MIT; вопрос AGPL + коммерческая лицензия отложен (см. §11).

## 1. Контекст и цель

Perekat сегодня — рабочее приложение для связи устройств: KDE Connect-совместимый протокол, релей, файлы, буфер обмена, ввод, телефонная оболочка. Код уже разложен на 19 пакетов, но ядро остаётся монолитом: `internal/core/core.go` — 862 строки, `internal/ipc/ipc.go` — 707 строк, а `core.readLoop` разбирает все типы пакетов одним `switch` (`internal/core/core.go:292-352`).

Цель: превратить Perekat в **основу для всего** — платформу, куда расширения добавляются как модули, не трогая ядро и не ломая совместимость. Платформа должна одновременно:

1. дать единый контракт модуля (пакеты, соединения, маршруты, UI) с явной сборкой и валидацией на старте;
2. дать типизированную шину событий вместо прямых вызовов между подсистемами;
3. дать мультиплексированные потоки с кредитами и поверх них — жизненный цикл задач;
4. согласовывать возможности через новый пакет `perekat.caps`, не меняя `protocol.Version = 8` (`internal/protocol/packet.go:14`);
5. заменить `switch` в `readLoop` табличным роутером.

Первые два арендатора платформы: **шеринг вычислений** (§6) и **MCP-сервер** (§7). Оба используют одни и те же `stream`, `task`, `event` и реестр модулей.

## 2. Не-цели

- Полноценный удалённый рабочий стол (только существующий ввод/указатель и KVM).
- Паритет iOS с Android; iOS-компаньон — позже, вне этого спека.
- Командные аккаунты, SSO, корпоративное управление.
- «AI desktop platform»: Perekat не запускает модели и не является агентом; MCP-сервер лишь отдаёт инструменты внешнему клиенту.
- Магазин плагинов, загрузка модулей из сети, `plugin`/reflection.
- Бесплатный публичный релей.
- Копирование функций TwinDesk один в один.

## 3. Текущее состояние

**Протокол и связь.**

- `protocol.Version = 8`; типы пакетов и `Capabilities` перечислены статически (`internal/protocol/packet.go:12-59`, `:63-85`). `Packet` — JSON с необязательным payload (`:89-95`), `Identity` — KDE Connect-совместимый (`:103-111`).
- `link.Link` держит TLS-соединение, очередь записи и буфер чтения; максимальный пакет — 32 MiB (`internal/link/link.go:27`, `:37-53`, `:214-223`, `:230-253`).
- Идентичность собирается в `app.run` из `protocol.Capabilities` с поправкой на отсутствие ввода (`internal/app/app.go:66-78`).

**Ядро.**

- `Core` хранит устройства, связи, буфер, передачу файлов, релей и настройки в одном объекте (`internal/core/core.go:112-159`).
- Приём: `readLoop` сначала обрабатывает `kdeconnect.pair` (`:301`), затем требует pairing (`:306`) и разбирает типы в `switch` (`:310`); неизвестное логируется и отбрасывается (`:349-350`).
- Приветствие после подключения/пары — `greet` (`:831-845`).
- Настройки — плоский `storedSettings` в `settings.json` (`internal/core/settings.go:52-73`, `:76`).
- Буфер: неэкспортированный `setClipboard` (`internal/core/features.go:142-156`); фоновая синхронизация запускается из `app.run` (`internal/app/app.go:93`).

**Локальный API.**

- HTTP поверх unix-сокета (`internal/ipc/ipc.go:34-43`, `:46-75`); все маршруты собираются в одном `Handler` (`:78-349`).
- Буфер: `GET /clipboard`, `POST /clipboard/use`, `POST /clipboard/pin`, `DELETE /clipboard` (`:243-256`). **Нет** `POST /clipboard` и экспортированного `Core.SetClip`.

**Сборка.**

- `app.run` вручную запускает горутины подсистем и список сервисов (`internal/app/app.go:91-119`).
- CLI — один `switch` по командам (`cmd/perekat/main.go:63-96`), демон — `daemon` (`:103`), телефонный демон — `phone` (`:68-70`, `:346-361`).

**Чего нет:** пакетов `internal/feature`, `internal/event`, `internal/stream`, `internal/task`; согласования возможностей; модульного реестра; MCP; вычислений.

## 4. Архитектура

### 4.1 Ядро модулей: `internal/feature`

Контракт минимальный и без магии. Модуль — обычное Go-значение, которое явно конструируется в `app.go`. Никакого `init()`-реестра, `plugin`, сканирования тегов сборки или reflection.

```go
package feature

type Version struct{ Major, Minor int }

func (v Version) AtLeast(w Version) bool // v.Major > w.Major || v.Major == w.Major && v.Minor >= w.Minor

type Module interface {
	Name() string
	Version() Version
	Lifecycle
}

type Lifecycle interface {
	Init(Host) error
	Start(context.Context) error
	Stop(context.Context) error
}

type Packet struct {
	Type        string
	DeviceID    string
	Body        json.RawMessage
	PayloadSize int64
	Port        int
}

type PacketHandler interface {
	PacketTypes() []string
	HandlePacket(context.Context, Packet) error
}

type Peer struct {
	ID       string
	Name     string
	Type     string
	Paired   bool
	Platform string
	Features map[string]Version
}

type Connector interface {
	Connected(context.Context, Peer) error
	Disconnected(Peer)
}

type Router interface {
	Handle(packetType string, h PacketHandler) error
}

type UIModule struct {
	ID    string          `json:"id"`
	Title string          `json:"title"`
	Entry string          `json:"entry"`
	State json.RawMessage `json:"state,omitempty"`
}

type UIProvider interface {
	UIManifest() UIModule
}

type Host interface {
	Log() *slog.Logger
	Events() *event.Bus
	Settings() *settings.Store
	Router() Router
	Devices() DeviceView
	Send(deviceID, packetType string, body any) error
	Tasks() *task.Manager
	Streams() *stream.Manager
	DataDir() string
}
```

`DeviceView` — узкий read-only интерфейс (`List() []DeviceInfo`, `Get(id string) (DeviceInfo, bool)`, `Paired(id string) bool`), чтобы модули не импортировали `internal/core` целиком.

```go
type Registry struct{ /* ... */ }

func NewRegistry() *Registry
func (r *Registry) Register(m Module)
func (r *Registry) InitAll(h Host) error
func (r *Registry) StartAll(ctx context.Context) error
func (r *Registry) StopAll(ctx context.Context) error
```

`Register` валидирует набор модулей и паникует при нарушении контракта: неверный набор модулей — это ошибка программиста при сборке, а не состояние во время работы. Сообщение паники называет модуль и конфликт:

1. `Name()` непустой, уникальный, соответствует `^[a-z][a-z0-9-]{1,31}$`.
2. `Version().Major >= 1`.
3. Если модуль реализует `PacketHandler`, `PacketTypes()` непуст и каждый тип уникален среди всех модулей; владелец типа запоминается.
4. Если модуль реализует `Router`, каждый зарегистрированный маршрут уникален и совпадает с одним из объявленных `PacketTypes()`.
5. Если модуль реализует `UIProvider`, `UIModule.ID` уникален и равен `Name()`; дубликат типа пакета, маршрута или UI-id — фатальная ошибка старта, а не предупреждение.
6. `StopAll` вызывается в обратном порядке регистрации; ошибки `Stop` логируются, но не отменяют остановку остальных.

Сборка в `app.go` явная:

```go
reg := feature.NewRegistry()
for _, m := range []feature.Module{
	battery.New(), ping.New(), clipboard.New(), input.New(),
	files.New(), compute.New(), mcp.New(),
} {
	reg.Register(m)
}
if err := reg.InitAll(host); err != nil {
	return fail(err)
}
services = append(services, func() error { return reg.StartAll(ctx) })
```

`Host` реализуется `app.Host` поверх `*core.Core`, шины, настроек, задач и потоков. Новые модули зависят только от `internal/feature`, `internal/protocol` и собственных пакетов.

### 4.2 Шина событий: `internal/event`

```go
package event

type Topic string
type Envelope struct {
	Topic   Topic
	At      time.Time
	Payload any
}

type Bus struct{ /* ... */ }

func New() *Bus
func (b *Bus) Publish(t Topic, payload any)
func (b *Bus) Subscribe(topics ...Topic) (<-chan Envelope, func())
```

Семантика: `Publish` никогда не блокируется; у каждой подписки буфер 256 конвертов, при переполнении отбрасывается самый старый и увеличивается счётчик `dropped`, доступный через `b.Dropped(topic)`. `Subscribe` возвращает канал и функцию отписки; после отписки канал закрывается. Начальные топики: `device.connected`, `device.disconnected`, `device.paired`, `device.unpaired`, `link.closed`, `task.state`, `stream.closed`, `settings.changed`, `compute.advertised`.

Правило: события описывают **факт**, а не команду. Команды идут через `Host`/IPC, события слушают UI, аудит и метрики.

### 4.3 Маршрутизатор пакетов: `internal/router`

```go
package router

type Handler func(context.Context, *link.Link, protocol.Packet) error

type Table struct{ /* ... */ }

func New() *Table
func (t *Table) Handle(packetType string, h Handler) error
func (t *Table) Dispatch(ctx context.Context, l *link.Link, p protocol.Packet) (handled bool, err error)
```

`readLoop` сохраняет два этапа: до pairing — только `kdeconnect.pair`; после pairing — `Dispatch`. Неизвестный тип возвращает `handled=false` и логируется на debug, как сегодня (`internal/core/core.go:349-350`). Ошибка обработчика логируется и не рвёт связь; рвут связь только ошибки чтения/записи.

### 4.4 Настройки: `internal/settings`

```go
package settings

type Store struct{ /* ... */ }

func Open(path string) (*Store, error)
func (s *Store) Register(ns string, defaults map[string]any) error
func (s *Store) Get(ns, key string, out any) (bool, error)
func (s *Store) Set(ns, key string, v any) error
func (s *Store) Snapshot(ns string) map[string]any
```

Файл `settings.json` версии 2:

```json
{"version": 2, "modules": {"core": {"downloadDir": "..."}, "compute": {"allowShell": false}}}
```

- При чтении файла без `version` старые верхнеуровневые поля переносятся в `modules.core`, старый файл сохраняется как `settings.v1.json`, новый пишется атомарно.
- `Register` задаёт defaults и схему ключей; `Set` отклоняет незарегистрированный namespace/ключ.
- Запись: временный файл в том же каталоге, `fsync`, `rename`, права `0600`.
- Пространства: `core`, `clipboard`, `compute`, `mcp`, `files`, `input`, `ui`.

### 4.5 IPC

`internal/ipc` становится сервером с регистрацией маршрутов, а не одним списком:

```go
type Server struct{ /* ... */ }

func New() *Server
func (s *Server) Handle(pattern string, h http.HandlerFunc)
func (s *Server) Serve(ctx context.Context, c *core.Core) error
```

Каждый модуль регистрирует свои маршруты в своём `Init`. Старый `Handler(c)` на время миграции остаётся обёрткой над `Server`. Контрактный тест хранит снимок таблицы маршрутов: шаг миграции не проходит, если набор маршрутов изменился без явного обновления снимка.

### 4.6 Потоки и задачи: `internal/stream`, `internal/task`

Поток мультиплексируется поверх существующей связи одним типом пакета `perekat.stream`; тело:

```json
{"id": 7, "kind": "open|data|credit|close|reset", "seq": 12, "credit": 65536, "code": 0, "meta": "<base64 JSON>", "data": "<base64>"}
```

- `id` — 32-битный номер. Сторона с меньшим `DeviceID` открывает нечётные id, с большим — чётные; коллизий нет.
- `data` несёт не более `stream.frame` байт (по умолчанию 64 KiB) и монотонный `seq` на направление.
- `credit` увеличивает окно получателя на указанное число байт.
- `open` несёт `meta` (назначение: `task.output`, `task.stdin`, `fs`, `mcp`), `close` — штатный EOF, `reset` — код ошибки.
- Начальное окно = `min(1 MiB, peer.stream.credit)`. Отправитель блокируется в `Write`, когда окно исчерпано; получатель выдаёт кредит только после того, как потребитель прочитал байты. Давление доходит до процесса задачи через pipe.

```go
package stream

type Options struct {
	Purpose       string
	InitialCredit int
	MaxFrame      int
}

type Stream struct{ /* io.ReadWriteCloser */ }

func (m *Manager) Open(ctx context.Context, deviceID string, opts Options) (*Stream, error)
func (m *Manager) Accept(purpose string) (<-chan *Stream, func())
```

```go
package task

type State string // submitted, accepted, running, succeeded, failed, cancelled, rejected, expired

type Task struct{ /* ... */ }

func (m *Manager) Submit(ctx context.Context, spec Spec) (*Task, error)
func (t *Task) Output() io.ReadCloser
func (t *Task) Progress(percent float64, message string)
func (t *Task) Cancel() error
func (t *Task) Wait(ctx context.Context) (Result, error)
```

Переходы: `submitted → accepted | rejected | expired` (30 с на решение), `accepted → running → succeeded | failed | cancelled`. Каждый переход публикуется в `task.state`.

## 5. Протокол и совместимость

**Правила.**

1. `protocol.Version` остаётся `8` (`internal/protocol/packet.go:14`) и не повышается для функций Perekat.
2. Новые типы пакетов имеют префикс `perekat.` и добавляются в `Capabilities` (`internal/protocol/packet.go:63-85`), как уже сделано для `perekat.input`. KDE Connect незнакомые capability игнорирует.
3. Неизвестный `perekat.*` пакет логируется на debug и отбрасывается, связь не закрывается.
4. Согласование идёт после pairing и до приветствия функций: `perekat.caps` в обе стороны. При переподключении — заново.
5. Нет `perekat.caps` у собеседника ⇒ версия всех функций `0` ⇒ функции выключены; KDE-функции работают как раньше.
6. В `kdeconnect.identity` никогда не попадают ресурсы, рецепты, нагрузка, имена MCP-инструментов и пути.
7. Тела JSON аддитивны: неизвестные поля игнорируются; удаление поля требует повышения major-версии функции.

**`perekat.caps`.**

```json
{
  "features": {"compute": 1, "stream": 1, "task": 1, "mcp": 1, "clipboard": 2, "files": 1, "input": 1, "ui": 1},
  "limits": {
    "stream.credit": 1048576, "stream.frame": 65536, "stream.max": 64,
    "task.max": 16, "compute.cpu": 8, "compute.mem": 34359738368,
    "compute.disk": 107374182400, "compute.gpu": 0, "mcp.request.max": 8388608
  },
  "platform": "linux",
  "arch": "amd64",
  "accept_tasks": true
}
```

Эффективная версия функции = `min(local, remote)`; функция включена при `>= 1`. Лимиты — ёмкости **получателя**: отправитель обязан соблюдать присланные значения, локальная сторона дополнительно ограничивает себя своими. `accept_tasks=false` у телефона: он может отправлять задачи, но не принимать.

## 6. Compute sharing

### 6.1 Пакеты

- `perekat.compute` — объявление ресурсов: `{"accept":true,"platform":"linux","arch":"amd64","cpu":{"cores":8,"load1":1.2},"mem":{"total":34359738368,"free":17179869184},"disk":{"free":107374182400},"gpu":[{"name":"...","mem":8589934592}],"recipes":["ffmpeg-cut","go-test"],"maxTasks":16}`. Отправляется в `greet` и далее не чаще раза в 30 с при изменении.
- `perekat.task.submit` `{task, recipe, args, limits{cpu,mem,disk,timeout}, stdin?}`
- `perekat.task.accept` `{task}`
- `perekat.task.reject` `{task, code, reason}`
- `perekat.task.output` `{task, stream:"stdout"|"stderr", seq, data}` (мелкий вывод) либо `{task, stream, streamID}` (поток)
- `perekat.task.progress` `{task, percent, phase, message}`
- `perekat.task.stdin` `{task, data}` или `{task, streamID}`
- `perekat.task.cancel` `{task, reason}`
- `perekat.task.exit` `{task, code, signal, startedAt, endedAt, usage{cpuMs,maxRSS}}`
- `perekat.task.artifact` `{task, name, size, sha256, streamID}`

`task` — `t_` + 128-битный случайный идентификатор в base32; генерирует отправитель.

### 6.2 Рецепты

`recipes.json` в каталоге конфигурации:

```json
{"ffmpeg-cut": {
  "description": "Cut a video",
  "argv": ["ffmpeg", "-y", "-i", "{input}", "-ss", "{start}", "-t", "{duration}", "{output}"],
  "inputs": {"input": "file", "start": "duration", "duration": "duration", "output": "path"},
  "limits": {"cpu": 4, "mem": "4GiB", "timeout": "1h"},
  "network": "none",
  "artifacts": ["{output}"]
}}
```

Правила:

- По умолчанию **без shell**: `argv` исполняется напрямую (`exec.Command`), без `sh -c`.
- Подстановки типизированы. `file`/`path` проходят через `filepath.EvalSymlinks` и должны лежать внутри `compute.workspace`; `duration` соответствует `^\d{1,6}(s|ms)?$`; значение с NUL отклоняется.
- `"shell": ["bash","-lc"]` разрешён только при `compute.allowShell=true`; тогда подтверждение показывает полную командную строку.
- `network: "none"` на Linux исполняется в сетевом namespace (`unshare -n`); на Windows такой рецепт отклоняется с `code: "unsupported"`. Без этого поля сеть разрешена и явно показана в подтверждении.

### 6.3 Подтверждение и приём

- Каждая задача требует явного подтверждения получателем: окно показывает отправителя, рецепт, раскрытый argv, лимиты и сеть. Кнопки Accept/Reject; через 60 с — автоматический Reject.
- Автоприём — матрица `compute.autoAccept[deviceID][recipe] = true`, по умолчанию пустая. Даже при автоприёме пишется аудит.
- Получатель зажимает запрошенные лимиты своими `compute.*` из caps и локальными максимумами.
- Телефон в v1 — только отправитель: его `perekat.compute` содержит `"accept": false`, задач он не принимает.

### 6.4 Изоляция и лимиты

Задачи всегда исполняются от имени пользователя; файловой изоляции (chroot/песочницы ФС) в v1 нет — есть лимиты ресурсов и рабочий каталог. Это явно пишется в подтверждении.

- **Linux:** при наличии user-менеджера systemd — `systemd-run --user --scope --collect -p MemoryMax=… -p CPUQuota=… -p TasksMax=… -- <argv>`; иначе — прямая cgroup v2 (`/sys/fs/cgroup/perekat.slice/task-<id>/`: `memory.max`, `cpu.max`, `pids.max`) плюс `prlimit --nofile=1024:1024 --nproc=… --fsize=… --core=0`. Окружение очищается до `PATH`, `HOME` (временный каталог задачи), `TMPDIR`, `LANG`. По завершении — `cgroup.kill` и удаление cgroup.
- **Windows:** Job Object на задачу (`JOB_OBJECT_LIMIT_PROCESS_MEMORY`, `JOB_OBJECT_LIMIT_JOB_MEMORY`, `JOB_OBJECT_LIMIT_ACTIVE_PROCESS`, `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`, ограничение CPU rate); процесс создаётся `CREATE_SUSPENDED | CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW`, назначается в job и возобновляется.
- Рабочий каталог — отдельный временный каталог задачи; артефакты отдаются только по объявлению `perekat.task.artifact`.

## 7. MCP-сервер

### 7.1 Команда и транспорт

`perekat mcp` (`cmd/perekat/main.go`): MCP поверх stdio, логи в stderr. Клиентом демона служит `internal/ipc.Client` через unix-сокет (`internal/ipc/ipc.go:34-43`). Используется официальный Go SDK `github.com/modelcontextprotocol/go-sdk v1.9.1`, ревизия спецификации `2026-07-28`.

`serverInfo`: `name = "perekat"`, `version = version.Version`. Сервер не запускает собственный демон: если сокет недоступен, инструменты возвращают ошибку «daemon is not running».

### 7.2 Инструменты

Сначала только чтение:

| Инструмент | Вход | IPC |
|---|---|---|
| `devices_list` | — | `GET /devices` |
| `fs_list` | `device`, `path` | `POST /fs` (op `list`) |
| `fs_read` | `device`, `path`, `maxBytes` | `GET /fs/raw` |
| `fs_search` | `device`, `path`, `query`, `limit` | `POST /fs` (op `search`) |
| `clipboard_history` | `limit` | `GET /clipboard` |
| `notifications_list` | — | `GET /notifications` |
| `transfers_list` | — | `GET /transfers` |

Затем запись (только через broker): `clipboard_set` → новый `POST /clipboard`; `send_text` → `POST /text`; `send_files` → `POST /send`; `fs_write` и `fs_paste`.

**Недостающий API:** `POST /clipboard` с телом `{"text":"..."}` и экспортированный `Core.SetClip(text string) error`. `SetClip` оборачивает существующий `setClipboard` (`internal/core/features.go:142-156`), обновляет `clip`/`clipTime` и запись истории без обратной пересылки, возвращает `204 No Content`.

### 7.3 Permission broker

```go
type Request struct {
	DeviceID string
	Tool     string
	Action   string // "read" | "write"
	Path     string
}

type Decision string // "allow" | "ask" | "deny"

type Broker interface {
	Authorize(context.Context, Request) (Decision, error)
}
```

Настройки пространства `mcp`:

```json
{"roots": ["/home/user/Documents"], "devices": {"<id>": {"read": "allow", "write": "ask"}},
 "tools": {"fs_write": "ask", "clipboard_set": "ask"}}
```

- Итоговое решение — самое строгое из: матрицы устройство × инструмент, матрицы инструмента, проверки пути. По умолчанию: чтение внутри roots — `allow`, запись — `ask`, неизвестное устройство — `deny`.
- Путь: только абсолютный; `filepath.Clean`; ближайший существующий предок проходит `filepath.EvalSymlinks`; результат обязан лежать внутри одного из roots. `..`, корень `/` и симлинк наружу отклоняются. Последний компонент открывается с `O_NOFOLLOW`, где возможно.
- `ask` в окне Perekat: MCP-процесс делает long-poll `POST /mcp/confirm` к демону, окно показывает модальное подтверждение. Если MCP-клиент объявляет elicitation (ревизия `2026-07-28`, `elicitation/create`), broker сначала спрашивает клиента по JSON-схеме `{confirm: boolean, reason: string}`; окно остаётся резервом. Таймаут 120 с — `deny`.
- Аудит: JSONL в `<state>/audit/mcp-YYYYMM.jsonl`, права `0600`, одна строка на вызов: `{"ts":"...","client":"...","tool":"fs_read","device":"...","path":"...","decision":"allow","outcome":"ok","bytes":123,"ms":4}`. Ротация по месяцам; файл только дописывается.

## 8. Миграция

Каждый шаг оставляет демон рабочим; между шагами `go test ./...` и characterization-тесты зелёные.

1. **Characterization tests.** Зафиксировать поведение: таблицу диспетчеризации `readLoop`, маршруты IPC, кодирование/декодирование `protocol.Packet`, pairing. Код не меняется.
2. **Packet router.** Ввести `internal/router`, перенести `switch` (`internal/core/core.go:310-351`) без изменения поведения.
3. **IPC split.** Ввести `ipc.Server`, зарегистрировать существующие маршруты; контрактный снимок таблицы маршрутов.
4. **Module kernel + battery pilot.** Ввести `internal/feature`; вынести батарею в первый модуль; `Register` валидирует дубликаты. Реестр собирается явно в `app.go`.
5. **Small features.** Перевести ping, ring, lock в модули; ядро оставляет pairing, устройства и связи.
6. **Namespaced settings store.** `internal/settings`, миграция v1 → v2, все чтения через Store.
7. **Clipboard.** Модуль буфера; `POST /clipboard` + `Core.SetClip`; история и изображения через Host.
8. **Input/KVM.** Модуль ввода и KVM; захват указателя и injector остаются за платформенным кодом.
9. **Files.** Модуль файлов и передач; FS-маршруты IPC переезжают в него.
10. **Platform services.** Relay, discovery и netfs оформляются как сервисы Host (не пакетные модули) с явным жизненным циклом.
11. **Stream/task.** `internal/stream` и `internal/task`, `perekat.stream`, кредиты, лимиты в caps.
12. **Compute.** `perekat.compute` и `perekat.task.*`, рецепты, подтверждение, cgroups/Job Objects, телефон-отправитель.
13. **MCP.** `perekat mcp`, read-only инструменты, broker, аудит, elicitation.
14. **UI manifest.** `UIProvider` и агрегированный `/ui`; старые ключи сохраняются на верхнем уровне.

## 9. Дорожная карта

Платформенная и продуктовая работа идут параллельно.

- **Сейчас:** реальное тестирование на Windows, изображения в буфере обмена везде, клавиатура при удалённом управлении, автообновление, подпись сборок.
- **После платформы:** macOS MVP, синхронизация одной папки («drive sync»), затем iOS-компаньон.
- **Лицензирование:** MIT сейчас; AGPL + коммерческая лицензия — отложенное решение.
- **Монетизация (кратко, без обязательств):** бесплатно локально и на своём релее; платный хостируемый релей; лицензия поддержки (supporter license); B2B-поддержка.

## 10. Риски

- **Совместимость с KDE Connect.** Новые типы и caps должны игнорироваться чужими клиентами; нужен smoke-тест с настоящим KDE Connect на каждом шаге протокола.
- **Overhead потоков.** JSON + base64 даёт ~33 % накладных; смягчается кадром 64 KiB и кредитным окном 1 MiB.
- **Безопасность compute.** Задачи идут от имени пользователя, без изоляции ФС; вредоносный рецепт может читать файлы пользователя. Компенсация: подтверждение, лимиты, аудит, запрет shell по умолчанию. Полная песочница — отдельное решение.
- **Prompt injection в MCP.** Содержимое файлов и уведомлений недоверенное; аргументы инструментов тоже. Broker обязан проверять путь и права независимо от модели.
- **Windows.** Job Objects и буфер обмена требуют реального железа; тесты только на CI недостаточны.
- **Миграция и перестройка.** Потеря настроек и регрессии ядра: атомарная запись с резервной копией, characterization-тесты на каждом шаге.
- **Стоимость релея.** Хостируемый релей без квот может быть злоупотреблён; нужны лимиты трафика и аккаунтов.

## 11. Открытые вопросы

- Лицензия: остаться на MIT или перейти на AGPL + коммерческая? Решение откладывается; код до решения остаётся MIT.
- Артефакты compute: v1 отдаёт их через `stream`; большие файлы позже можно отдавать через payload-порт связи.
- Elicitation: не все MCP-клиенты её поддерживают; окно Perekat остаётся обязательным резервом.
- Песочница macOS (MVP): механизм изоляции ресурсов будет выбран при переносе compute на macOS.
- Приём задач на Android/iOS: после появления безопасной песочницы на телефоне.

## 12. Критерии готовности

- `protocol.Version` остаётся `8`; KDE Connect-устройство рядом работает как раньше.
- `go test ./...` зелёный на Linux и Windows; characterization-тесты не менялись по смыслу ни на одном шаге миграции.
- Реестр модулей падает на старте при дубликате типа пакета, маршрута или UI-id; тест это подтверждает.
- Ни один модуль не импортирует `internal/core` напрямую, кроме `app` и самого kernel-слоя.
- `perekat mcp` проходит conformance-тесты SDK v1.9.1 (ревизия `2026-07-28`); read-only инструменты не выполняют запись.
- Compute-задача с превышением `memory.max` убивается cgroup/Job Object, а не всей системой; тест с аллокацией больше лимита это проверяет.
- Попытки выйти из roots через `..`, симлинк и абсолютный корень дают `deny` и запись в аудит.
- Строка аудита валидируется по схеме; файл `0600`, только дописывается.
- `POST /clipboard` и `Core.SetClip` покрыты тестами: текст попадает в буфер и историю, но не пересылается обратно отправителю.
- Демон поднимается после каждого шага миграции; снимок IPC-маршрутов обновляется только осознанно.
