# Дизайн: общий слой stream/task

Статус: черновик спецификации. Реализация не входит в эту задачу.
Контекст: переиспользуем существующий control link (`internal/link`) для
мультиплексирования потоков, чтобы один и тот же слой нёс и compute sharing,
и MCP, поверх уже спаренных устройств.

Ограничения текущего кода, на которые опирается дизайн:

- `Link.Send` держит один `wmu` и пишет без дедлайна
  (`internal/link/link.go:213-223`); заблокированная запись блокирует всех.
- `Link.Receive` читает newline-delimited JSON, лимит пакета 32 MiB
  (`internal/link/link.go:27`, `internal/link/link.go:229-253`).
- `core.readLoop` синхронный: один медленный обработчик останавливает все
  пакеты устройства (`internal/core/core.go:292-368`).
- Один link на устройство (`internal/core/core.go:248-290`).
- Payload-файлы идут отдельными TLS-соединениями с pinning сертификата
  (`internal/link/payload.go:24-31`, `internal/link/payload.go:99-110`),
  в том числе через relay (`internal/relay/client.go:260-281`).

## 1. Цели и не-цели

Цели:

- мультиплексированные двунаправленные потоки поверх одного link;
- backpressure на каждом потоке и на уровне мукса;
- отмена через `context.Context` и явный reset;
- единый транспорт для compute (`compute.exec`) и MCP (`mcp.transport`);
- совместимость со старыми пирами: без `perekat.stream` всё работает как сейчас.

Не-цели:

- не RPC-фреймворк: нет схемы IDL, кодогенерации, retries и сериализации
  объектов за пределами JSON;
- не система плагинов: сервисы регистрируются статически в коде демона,
  authorization hook решает, можно ли их вызывать;
- не замена payload-соединениям для больших файлов (`internal/link/payload.go`);
- не сохраняемость: потоки живут только пока жив link, после рестарта дэмона
  задача не возобновляется.

## 2. Wire format

### 2.1 Envelope

Новый тип пакета `perekat.stream` добавляется в константы и `Capabilities`
(`internal/protocol/packet.go:63-85`). Используется существующий конверт
`protocol.Packet` (`internal/protocol/packet.go:89-95`): `Body` содержит
`Frame` целиком. Link остаётся прежним, base64 для `data` делает
`encoding/json` автоматически.

```go
const TypeStream = "perekat.stream" // тело: Frame
const TypeCaps   = "perekat.caps"   // тело: Limits
```

`Packet.ID` (миллисекунды) не используется для упорядочивания; порядок задаёт
`Frame.Seq`.

### 2.2 Frame

```go
type Kind string

const (
    KindOpen   Kind = "open"
    KindData   Kind = "data"
    KindClose  Kind = "close"
    KindReset  Kind = "reset"
    KindWindow Kind = "window"
)

type Frame struct {
    Stream  uint64 `json:"stream"`            // 0 зарезервирован
    Kind    Kind   `json:"kind"`
    Service string `json:"service,omitempty"` // только в open
    Seq     uint64 `json:"seq,omitempty"`     // 0 в open; дальше 1,2,3...
    Data    []byte `json:"data,omitempty"`    // base64 в JSON
    Credit  int    `json:"credit,omitempty"`  // только в window и open
    Error   string `json:"error,omitempty"`   // reset/close с ошибкой
}
```

Правила кодека:

- `MaxFrameData = 64 KiB`; кадр обязан влезать в `min(maxPacket пира, 32 MiB)`
  за вычетом JSON-обвязки. Пакет больше лимита режется на несколько кадров.
- Неизвестные JSON-поля игнорируются (forward compatibility); неизвестный
  `kind`, `stream == 0`, `open` с пустым `service`, `data` до `open` или после
  `close` — нарушение протокола.
- `data` в `close` запрещён; `credit` в `data` игнорируется.

### 2.3 Chunk size и окно

Дефолты: `MaxFrameData = 64 KiB`, `StreamWindow = 1 MiB` (16 чанков),
`MaxStreams = 64` на пира. Окно — это количество байт, которые отправитель
может послать в поток без нового кредита.

### 2.4 Flow control

- В `open` отправитель получает `credit = W` (получатель пишет своё окно).
- Каждый `data` уменьшает кредит отправителя на `len(Data)`. При `credit == 0`
  `Write` блокируется до `window` или отмены контекста.
- Получатель возвращает кредит только когда приложение реально прочитало
  байты из `Stream.Read`, а не когда кадр пришёл в буфер. Это и есть
  backpressure: медленный consumer останавливает отправителя, а не память.
- Возврат батчится: `window` отправляется, когда накопилось `>= W/2` или когда
  окно было нулевым. `window` с `credit == 0` допустим и означает «всё ещё
  не читаю»; получатель обязан послать новый `window` после чтения.
- Инвариант памяти: буфер потока `<= W`, суммарно `<= MaxStreams * W` на пира
  плюс очередь writer'а.

### 2.5 Упорядочивание, ID, сервисы, версии

- TCP даёт порядок кадров. `Seq` в потоке строго последовательный: `open` = 0,
  первый `data` = 1, `close` = последний data + 1. Несовпадение — reset
  `ErrProtocol` (это баг или атака, не переупорядочивание).
- Между потоками порядка нет; один поток не блокирует другой.
- ID: `uint64`, 0 зарезервирован. Сторона с меньшим `DeviceID` выделяет
  нечётные ID, с большим — чётные, монотонно. Это симметрично для direct и
  relay и не зависит от `Link.Dialed`; тот же приём уже используется для
  выбора link (`internal/core/core.go:266-273`). Повторное использование ID
  запрещено (запас 2^63).
- Сервисы: `namespace.verb`, только lowercase и точки. Зарезервировано
  `perekat.*` для ядра. В этой итерации: `compute.exec`, `compute.exec.io`,
  `mcp.transport`, `mcp.call`.
- Версия: при подключении обе стороны, если в `Capabilities` есть
  `perekat.stream`, шлют `perekat.caps`:

```go
type Limits struct {
    Version      int `json:"version"`                // 1
    MaxPacket    int `json:"maxPacket,omitempty"`
    StreamWindow int `json:"streamWindow,omitempty"`
    MaxStreams   int `json:"maxStreams,omitempty"`
}
```

Эффективные лимиты = `min(local, remote)` с полом (например, окно не меньше
256 KiB). Без `perekat.caps` берутся дефолты. Пир без `perekat.stream` не
получает stream-пакеты вовсе.

## 3. Go-интерфейсы

```go
// internal/stream
type Stream interface {
    io.ReadWriteCloser
    Context() context.Context // отменяется при reset, close и смерти link
    ID() uint64
    Service() string
    Reset(err error) error
    CloseWrite() error
}

type OpenOptions struct {
    Service string
    Header  []byte // первый data-кадр, необязателен
    Window  int    // 0 = эффективное окно мукса
}

type ServiceHandler func(ctx context.Context, s Stream) error

type Mux interface {
    Open(ctx context.Context, opts OpenOptions) (Stream, error)
    Accept() (Stream, error)
    Handle(service string, h ServiceHandler) error
    Close() error
    Done() <-chan struct{}
    Err() error
}

type Config struct {
    Link        *link.Link // Send/Receive; Done() для закрытия
    Peer        protocol.Identity
    MaxStreams  int
    Window      int
    FrameData   int
    Authorize   func(peer protocol.Identity, service string) error
    OnOpen      func(StreamInfo) // audit hook
}
```

Ошибки и семантика:

```go
var (
    ErrClosed        = errors.New("mux closed")
    ErrPeerGone      = errors.New("peer disconnected")
    ErrTooManyStreams = errors.New("too many streams")
    ErrWindowExceeded = errors.New("peer exceeded window")
    ErrProtocol      = errors.New("stream protocol violation")
    ErrStreamReset   = errors.New("stream reset")
)

type StreamError struct {
    Stream uint64
    Code   string // "canceled", "timeout", "exec", "protocol", ...
    Err    error
}
```

- `Open` ограничивается `ctx` только на время открытия; после успеха поток
  живёт до reset/close/смерти link.
- `Read` и `Write` возвращают `ctx.Err()`, если контекст потока отменён;
  `Write` при нулевом окне ждёт `window`, отмены или закрытия.
- `Close` мукса отменяет все контексты, шлёт reset по открытым потокам
  (best effort) и закрывает link.
- `Handle` регистрирует обработчик; повторная регистрация сервиса — ошибка.

Writer goroutine на link (обязателен, потому что `Link.Send` держит один
мьютекс без дедлайна, `internal/link/link.go:213-223`):

```go
type writer struct {
    q    chan Frame // bounded: maxStreams*2 + 64
    link *link.Link
    done chan struct{}
}

func (w *writer) run() {
    for {
        select {
        case f := <-w.q:
            // Дедлайн записи, чтобы мёртвый пир не держал wmu вечно.
            w.link.SetWriteDeadline(time.Now().Add(10 * time.Second))
            _ = w.link.Send(framePacket(f))
            w.link.SetWriteDeadline(time.Time{})
        case <-w.done:
            return
        }
    }
}
```

Требуется небольшое расширение `link`: `SetWriteDeadline(time.Time)` под тем
же `wmu` (сейчас дедлайн снимается после handshake,
`internal/link/link.go:162`). Читающий цикл мукса никогда не пишет напрямую:
`window`-кадры он кладёт в очередь, коалессируя не больше одного pending
`window` на поток, поэтому очередь не может быть залита управляющими кадрами.
Data-кадры попадают в очередь только после списания кредита, поэтому их объём
уже ограничен окнами.

## 4. Слой задач

```go
type State string

const (
    StateQueued   State = "queued"
    StateRunning  State = "running"
    StateDone     State = "done"
    StateFailed   State = "failed"
    StateCanceled State = "canceled"
)

type Request struct {
    ID      string            `json:"id"`
    Service string            `json:"service"`
    Method  string            `json:"method"`
    Args    json.RawMessage   `json:"args,omitempty"`
    Meta    map[string]string `json:"meta,omitempty"`
}

type Update struct {
    ID       string          `json:"id"`
    State    State           `json:"state"`
    Progress float64         `json:"progress,omitempty"` // 0..1, -1 = неизвестно
    Message  string          `json:"message,omitempty"`
    Result   json.RawMessage `json:"result,omitempty"`
    Err      string          `json:"err,omitempty"`
}

type Handler func(ctx context.Context, req Request, emit func(Update)) (json.RawMessage, error)

type Registry struct {
    mu       sync.RWMutex
    handlers map[string]Handler
}

func (r *Registry) Register(service string, h Handler) error
func (r *Registry) Dispatch(ctx context.Context, s Stream) error

type Client struct{ Mux Mux }

func (c *Client) Run(ctx context.Context, service string, req Request,
    onUpdate func(Update)) (json.RawMessage, error)
```

Формат на потоке: newline-delimited JSON, как у `protocol.Packet`. Первый
`data` — `Request`, далее `Update` до финального (`done|failed|canceled`) и
`close`. `Client.Run` открывает поток, пишет запрос, читает обновления,
вызывает `onUpdate` синхронно (медленный callback создаёт backpressure, а не
копится в памяти) и возвращает финальный результат. `ctx.Done()` → reset
потока с кодом `canceled` и ожидание закрытия.

Compute: сервис `compute.exec` принимает `Request` с argv/env/dir/timeout и
создаёт сессию по `task` из `Meta`. Клиент открывает `compute.exec` (control)
и три `compute.exec.io` с заголовком `{"task": "...", "role": "stdin|stdout|stderr"}`.
Серверный `compute.exec` ждёт IO-потоки, подключает их к `exec.Cmd`, шлёт
`Update` с pid и exit code. Отмена контекста убивает процесс (SIGKILL после
grace), IO-потоки сбрасываются. `stdout/stderr` читаются в отдельные горутины,
чтобы полный stderr не блокировал stdout.

MCP: `mcp.transport` несёт JSON-RPC 2.0 построчно (как stdio-транспорт MCP).
Долгие tool calls отвечают `notifications/progress` с `progressToken`;
отмена клиента идёт как `notifications/cancelled`, а если сервер не ответил
за grace-период — `Stream.Reset`. Для изоляции одного вызова можно открыть
`mcp.call` с JSON-RPC запросом в заголовке и результатом в `close`.

## 5. Отказы

- Обрыв пира: `Link.Done()` → `Mux.Close()` → все потоки получают
  `ErrPeerGone`, контексты отменяются, `compute` убивает дочерние процессы.
  Задача не «завершается успешно» задним числом: клиент видит `failed` с
  `unknown result`, если ответ мог быть доставлен.
- Рестарт дэмона: потоки эфемерны. После реконнекта мукс создаётся заново,
  лимиты пересогласуются. Идемпотентность — на уровне `Request.ID`.
- Медленный consumer: кредит не возвращается → отправитель блокируется;
  память ограничена окном. Медленный writer: очередь writer'а ограничена,
  `Open`/`Write` возвращают `ErrBackpressure` (или ждут ctx).
- Битый кадр: ошибка JSON в stream-пакете → reset потока `ErrProtocol`;
  неизвестный `kind`, скачок `seq`, превышение окна → reset. Три нарушения
  от одного пира за минуту → закрытие мукса. Ошибка декодирования на уровне
  `protocol.Decode` остаётся `link.ErrMalformed`, и link продолжает работу,
  как сейчас (`internal/core/core.go:295-298`).
- Исчерпание ресурсов: `maxStreams` на пира, `maxFrame`, окно, очередь
  writer'а, таймаут простоя потока (5 мин без data/window → reset).
- DoS: опен-кадры ограничены token bucket (например, 10 открытий/сек на
  пира); все лимиты применяются до выделения буферов; `data` не больше
  объявленного окна.

## 6. Безопасность

- Мукс только для спаренных пиров: создаётся после `trust.Matches`
  (`internal/core/core.go:242`, `internal/core/core.go:305-309`).
- `Authorize(peer, service)` вызывается на каждый `open` до создания
  обработчика; дефолт — явный allowlist. `mcp.transport` требует
  пользовательского включения, `compute.exec` может требовать подтверждения
  на каждую сессию (политика — вне этого документа).
- Никакой безграничной буферизации: окно + `maxStreams` + очередь.
- Audit hooks: `OnOpen`/`OnClose` с `{peer, service, stream, bytes, duration}`,
  структурные логи; содержимое `data` не логируется.
- Только существующий TLS-канал; отдельной аутентификации у потоков нет.

## 7. План тестов

- Unit для кодека кадров: round-trip всех `kind`, base64, неизвестные поля,
  пустой `service`, превышение `MaxFrameData`.
- Mux handshake на `net.Pipe`: open/accept, оба направления, ID parity.
- Учёт кредита: отправитель блокируется при 0, возобновляется после
  `window`, получатель возвращает кредит только после `Read`.
- Отмена: `ctx cancel` → reset, обработчик видит `ctx.Done()`, `Write`
  возвращает `ctx.Err()`.
- Гонки: весь пакет `go test -race ./internal/stream/...`.
- Fuzz: `FuzzDecodeFrame` (не паниковать, не выделять больше лимита),
  `FuzzFrameSequence` (произвольная последовательность не ломает инварианты).
- Интеграция: loopback link по образцу `connectPair`
  (`internal/link/link_test.go:50`), через него compute echo и MCP
  initialize/tool call; отдельный прогон через relay payload не нужен —
  мукс работает поверх control link.

## 8. Миграция

1. Пакет `internal/stream` + тесты, без подключения к демону: кодек, лимиты,
   writer, мукс на `net.Pipe`.
2. `TypeStream`/`TypeCaps` в `protocol`, ветка в `core.readLoop`
   (`internal/core/core.go:310-351`) с передачей кадра муксу; мукс стартует
   только при наличии capability у обоих. Старые пакеты идут прежним путём.
3. Первый tenant: `compute.exec` за флагом функции; CLI/UI показывают
   прогресс через `Update`.
4. Второй tenant: `mcp.transport`, затем `mcp.call`.
5. После стабилизации можно перевести на мукс новые perekat-фичи, но не
   KDE Connect-совместимые типы.

Остаётся legacy: все `kdeconnect.*` и текущие `perekat.*` типы, side
payload-соединения для файлов (`internal/link/payload.go`), relay label
`payload:*` (`internal/relay/client.go:269-281`), существующие обработчики в
`core`. Мукс трогает только control link и не меняет формат идентичности
(`internal/protocol/packet.go:102-111`).
