# План: фундаментное ядро Переката

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Вынести основу платформы: табличный роутер пакетов, разбитый IPC, шину событий и контракт модуля, не меняя поведение демона.

**Architecture:** Инкрементальные шаги поверх существующего демона; после каждого шага проект собирается и проходит тесты. Сначала механические извлечения (router, IPC), затем изолированные пакеты (event, feature), затем negotiation и stream/task. Compute и MCP идут отдельными планами.

**Tech Stack:** Go 1.27, standard library и существующие зависимости.

**Spec:** `docs/superpowers/specs/2026-12-10-platform-expansion-design.md`

## Global Constraints

- `protocol.Version = 8` и семантика `kdeconnect.*` не меняются.
- Ни одного production-изменения без падающего теста.
- После каждой задачи: `go test -race ./internal/... -count=1` и `go vet ./internal/... ./cmd/perekat`.
- Новые зависимости — только с согласия.
- Комментарии в коде на английском, документы на русском.
- `internal/deploy` требует собранных relay-бинарников: перед полной сборкой `make relay`.

## Review Focus

- Неизвестный тип пакета: debug-лог, ссылка остаётся живой.
- Пакет от несопряжённого устройства: отбросить, кроме `kdeconnect.pair`.
- Дубликат типа пакета или маршрута: паника на старте, а не тихий перехват.
- Старый пир без `perekat.caps`: считается версией 1 и не отключается.
- Медленный обработчик не блокирует read loop (проверяется в stream/task).

---

## Task 1: Табличный роутер пакетов

**Files:**
- Modify: `internal/core/core.go:292-368`
- Create: `internal/core/router.go`
- Test: `internal/core/routing_test.go` (существует)

**Interfaces:**
- Produces: `type packetHandler func(l *link.Link, p protocol.Packet)`; `func (c *Core) packetRoutes() map[string]packetHandler`; `var ignoredPackets = map[string]string{...}`.
- Consumes: `Core.readLoop` (сам себя).

- [ ] **Step 1: Убедиться, что текущие тесты зелёные**

Run: `go test ./internal/core/ -run 'Routing|ReadLoop' -count=1 -v`
Expected: PASS.

- [ ] **Step 2: Написать падающий тест полноты таблицы**

```go
func TestPacketRoutesCoverCapabilities(t *testing.T) {
	c := newTestCore(t)
	routes := c.packetRoutes()
	for _, typ := range protocol.Capabilities {
		_, routed := routes[typ]
		_, ignored := ignoredPackets[typ]
		if !routed && !ignored {
			t.Errorf("capability %s is neither routed nor explicitly ignored", typ)
		}
		if routed && ignored {
			t.Errorf("capability %s is both routed and ignored", typ)
		}
	}
}
```

`kdeconnect.pair` обрабатывается до таблицы и в неё не входит.

- [ ] **Step 3: Запустить и увидеть падение**

Run: `go test ./internal/core/ -run TestPacketRoutesCoverCapabilities -count=1`
Expected: FAIL `undefined: c.packetRoutes`.

- [ ] **Step 4: Реализовать `router.go` и переписать `readLoop`**

Перенести case-ы в карту 1:1. Сохранить порядок особых случаев: `TypePair` до проверки сопряжения; затем `trust.Matches`; затем lookup; `default` → debug-лог. Маркерные типы (`TypePeer`, `TypeScroll`) и `TypeIdentity` кладутся в `ignoredPackets` с причиной.

Run: `go test ./internal/core/ -race -count=1`
Expected: PASS.

- [ ] **Step 5: Коммит**

```bash
git add internal/core/router.go internal/core/core.go internal/core/routing_test.go
git commit -m "Ядро: табличный роутер пакетов"
```

## Task 2: Разбиение IPC

**Files:**
- Modify: `internal/ipc/ipc.go:78-349`
- Create: `internal/ipc/routes.go`
- Test: `internal/ipc/ipc_test.go`, `internal/ipc/ipc_serve_test.go` (существуют)

**Interfaces:**
- Produces: `Handler(c *core.Core) http.Handler` — сигнатура не меняется; внутри групповые `registerDeviceRoutes`, `registerFileRoutes`, `registerClipboardRoutes`, `registerSettingsRoutes`, `registerRelayRoutes`, `registerTransferRoutes`.
- Consumes: ничего из Task 1.

- [ ] **Step 1: Базовая линия**

Run: `go test ./internal/ipc/ -count=1`
Expected: PASS.

- [ ] **Step 2: Написать падающий тест уникальности маршрутов**

Вынести список маршрутов в `func routes(c *core.Core) []route` с полями `Method`, `Pattern`, `Handler`; тест проверяет, что пары method+pattern не повторяются, и что каждый маршрут имеет ненулевой handler.

- [ ] **Step 3: Запустить и увидеть падение**

Run: `go test ./internal/ipc/ -run TestRoutesUnique -count=1`
Expected: FAIL `undefined: routes`.

- [ ] **Step 4: Реализовать**

`routes.go` собирает список по доменам, `Handler` регистрирует его в `http.ServeMux`. Поведение и URL-ы не меняются.

Run: `go test ./internal/ipc/ -race -count=1`
Expected: PASS.

- [ ] **Step 5: Коммит**

```bash
git add internal/ipc/routes.go internal/ipc/ipc.go internal/ipc/*_test.go
git commit -m "IPC: маршруты по доменам"
```

## Task 3: Шина событий (`internal/event`)

**Files:**
- Create: `internal/event/event.go`, `internal/event/event_test.go`

**Interfaces:**
- Produces: `type Event interface{ Name() string }`; `type Bus struct`; `func New() *Bus`; `func (b *Bus) Publish(e Event)`; `func (b *Bus) Subscribe(name string, fn func(Event)) (cancel func())`; `func Subscribe[T Event](b *Bus, fn func(T)) (cancel func())`; `func Publish[T Event](b *Bus, e T)`.

- [ ] **Step 1: Тесты** (доставка по имени, типизированная подписка, отписка, publish без подписчиков, паника подписчика не роняет publish).
- [ ] **Step 2:** Run: `go test ./internal/event/ -count=1` → FAIL.
- [ ] **Step 3:** Реализовать `Bus` с `sync.RWMutex`, `recover` вокруг подписчика.
- [ ] **Step 4:** Run: `go test ./internal/event/ -race -count=1` → PASS.
- [ ] **Step 5:** Commit: `git commit -m "События: типизированная шина"`.

## Task 4: Контракт модуля (`internal/feature`)

**Files:**
- Create: `internal/feature/feature.go`, `internal/feature/registry.go`, `internal/feature/registry_test.go`

**Interfaces:** `Module`, `Host`, `Lifecycle`, `PacketHandler`, `Connector`, `Router`, `UIProvider`, `Capability`, `Peer`, `Store`, `Registry`, `NewRegistry`, `(*Registry).PacketHandler`, `(*Registry).Routes`, `(*Registry).Capabilities` — как в спеке.

- [ ] **Step 1: Тесты инвариантов реестра** (дубль типа пакета → panic; дубль method+pattern → panic; `Capability` без `PacketHandler` → panic; корректный набор → ок; `MinPeer > Version` → panic).
- [ ] **Step 2:** Run: `go test ./internal/feature/ -count=1` → FAIL.
- [ ] **Step 3:** Реализовать реестр; паники только при сборке, не в рантайме.
- [ ] **Step 4:** Run: `go test ./internal/feature/ -race -count=1` → PASS.
- [ ] **Step 5:** Commit: `git commit -m "Модули: контракт и реестр"`.

## Task 5: Negotiation `perekat.caps`

**Files:**
- Modify: `internal/protocol/packet.go`, `internal/core/core.go` (greet/handle)
- Create: `internal/core/caps.go`, `internal/core/caps_test.go`

**Interfaces:**
- `const TypeCaps = "perekat.caps"`; `type Caps struct{ V int; Features map[string]int; Limits Limits }`; `type Limits struct{ MaxPacket, StreamWindow, MaxStreams, MaxTasks int }`; `type PeerCaps struct{ CanReceive, CanSend map[string]bool; Features map[string]int; Limits Limits }`; `func Negotiate(self []feature.Capability, id protocol.Identity, hello *Caps) PeerCaps`; `func (p PeerCaps) Supports(feature string, min int) bool`.

- [ ] **Step 1: Тесты** (нет hello → v1; hello с меньшей версией → min; лимиты урезаются до минимума; Supports).
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Реализовать; отправлять caps в `greet` только пиру, который объявил `perekat.peer`.
- [ ] **Step 4:** Run: `go test ./internal/core/ -race -count=1` → PASS.
- [ ] **Step 5:** Commit: `git commit -m "Протокол: negotiation возможностей"`.

## Task 6: Stream/task mux

**Files:**
- Create: `internal/stream/{stream.go,mux.go,frame.go,frame_test.go,mux_test.go}`, `internal/task/{task.go,registry.go,task_test.go}`

**Interfaces:** по `docs/superpowers/specs/stream-task-design.md`.

- [ ] **Step 1: Тесты кодека фрейма** (round-trip, битые данные, лимит размера, неизвестный kind).
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Реализовать кодек.
- [ ] **Step 4: Тесты mux** (открытие/принятие, кредитное окно, отмена через context, `-race`, goleak если доступен).
- [ ] **Step 5:** Реализовать mux с writer-горутиной на ссылку и ограниченной очередью.
- [ ] **Step 6:** Run: `go test ./internal/stream/ ./internal/task/ -race -count=1` → PASS.
- [ ] **Step 7:** Commit: `git commit -m "Потоки: мультиплексор и задачи"`.

---

## Волны

- **Волна 2 (сейчас):** Task 1 (worktree), Task 2 (worktree), Tasks 3–4 (новые пакеты).
- **Волна 3:** Task 5, Task 6, пилот модуля `battery`.
- **Отдельные планы:** compute и MCP.
