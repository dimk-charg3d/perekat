# W5 stress: fuzzing, chaos and soak

- **Дата:** 2026-12-21
- **Ветка:** `design/platform-expansion` (HEAD `28b9a03` на момент старта)
- **Хост:** Linux, 16 ядер, 15 GiB RAM, Go 1.27.4
- **Зона:** `internal/qa/**` и `analysis/`; продуктовый код не менялся.

## Что добавлено

| Файл | Что |
|---|---|
| `internal/qa/fuzz_test.go` | новые `FuzzUITreeParser` (`screen.ParseUITree`) и `FuzzMacroParser` (`macros.ParseFormat` JSON+YAML); `startMCPHTTP` стал общим для теста и фаззера, рукопожатие вынесено в `mcpHandshakeClient` без `testing.T` |
| `internal/qa/helpers_test.go` | `testTB` — общий минимум `*testing.T` и `*testing.F` |
| `internal/qa/stress_test.go` | `TestMCPTwentyConcurrentSessions`, `TestMCPNetworkFlapping`, `TestStreamAbortsOverLink`, `TestHangingLLMRespectsCancel` |
| `internal/qa/soak_test.go` | `TestSoak`, включается только `PEREKAT_SOAK=1` |

## 1. Фаззинг

Команды (по одному таргету за прогон, 8 воркеров):

```sh
go test ./internal/qa -run '^$' -fuzz '^FuzzMCPJSONRPC$'   -fuzztime 90s -parallel 8
go test ./internal/qa -run '^$' -fuzz '^FuzzUITreeParser$' -fuzztime 45s -parallel 8
go test ./internal/qa -run '^$' -fuzz '^FuzzMacroParser$'  -fuzztime 45s -parallel 8
```

| Таргет | Длительность | Execs | Новых интересных входов | Падений |
|---|---|---|---|---|
| `FuzzMCPJSONRPC` | 90 s | 498 014 | 78 | 0 |
| `FuzzUITreeParser` | 45 s | 613 659 | 297 | 0 |
| `FuzzMacroParser` | 45 s | 641 232 | 388 | 0 |

Падений не было, поэтому `testdata/fuzz/<таргет>/` не создавался: Go пишет туда только
упавшие входы. Корпус интересных входов остался в кэше (`$GOCACHE/fuzz`).

**Тренд `FuzzMCPJSONRPC`:** пропускная способность падала с ~12 000 exec/s в начале до
~1 000 exec/s к 90-й секунде. Кандидат: таргет не завершает MCP-сессии (`DELETE`), а сервер
по умолчанию держит сессию 30 минут (`internal/mcp/http.go`, `DefaultHTTPSessionTimeout`),
поэтому за прогон копятся десятки сессий. Это поведение тестового таргета, а не
доказанный баг продукта; чтобы это подтвердить, нужен прогон с подсчётом сессий и памяти.

## 2. Chaos под `-race`

```sh
go test -race ./internal/qa -run 'TestMCPTwentyConcurrentSessions|TestMCPNetworkFlapping|TestHangingLLMRespectsCancel' -count=1 -v
go test -race ./internal/qa -run 'TestStreamAbortsOverLink' -count=1 -v
```

Все PASS, ни одной гонки. Что именно гонялось:

### 20 конкурентных MCP-сессий (`TestMCPTwentyConcurrentSessions`)

- 20 горутин, каждая: `initialize` + `notifications/initialized`, затем 20 POST-ов
  вперемешку из `tools/list`, `tools/call` (валидного, с отрицательным offset,
  несуществующего инструмента), `resources/list`, `prompts/list`, неизвестного метода,
  `not json`, `null` и `[]`.
- Итог: 20 разных `Mcp-Session-Id` (дубликатов нет), 400 запросов получили ответ,
  5xx не было, после всплеска новая сессия и `tools/list` отвечают 200.

### Переключение сети (`TestMCPNetworkFlapping`)

- MCP-сервер за TCP-прокси, который на 3 секунды периодически рвёт **все** соединения
  (40 мс «сети нет» / 120 мс «сеть есть»), 8 клиентов одновременно переподключаются.
- Итог: 4 332 попытки, 154 полных round trip через прокси; ни одного зависания
  (у клиентов таймаут 3 с), после восстановления сети новая сессия и запрос работают.

### Обрывы потоков screen.v1 / input.v1 / fs.v1 (`TestStreamAbortsOverLink`)

- Два настоящих ядра `core.Core` соединены по TCP (петля разрешена через
  `PEREKAT_SAME_HOST`, порт из диапазона протокола), сервер отдаёт `screen.v1` и
  `input.v1` через `core.ScreenHandler`/`core.InputHandler`, `fs.v1` обслуживается всегда.
- По 20 обрывов на сервис: закрытие без запроса; половина запроса; полный запрос и
  чтение первых байт ответа; полный запрос без чтения. После каждого — `Reset`.
- После 20 обрывов каждый сервис обязан полностью ответить на новый запрос
  (`RequestScreen`, `RequestInput`, `fs.v1` list с `id=final`). Все три ответили.
- Темп 110 мс между открытиями: у mux лимит 10 открытий/с на пира, иначе открытие
  отклоняется ещё до сервиса.

### Зависающий LLM-сервер (`TestHangingLLMRespectsCancel`)

`httptest`-сервер, который не отвечает, пока контекст клиента не закончится:

| Случай | Ожидание | Факт |
|---|---|---|
| deadline 200 мс, обычный запрос | `context.DeadlineExceeded` за < 3 с | PASS, ~0.2 с |
| cancel после прихода запроса | `context.Canceled` за < 3 с | PASS, мгновенно |
| поток начал тело и завис | возврат за < 3 с | PASS, 0.3 с, но текст ошибки другой (см. находки) |

## 3. Soak

```sh
PEREKAT_SOAK=1 PEREKAT_SOAK_DURATION=15m go test ./internal/qa -run '^TestSoak$' -count=1 -v -timeout 25m
```

**Итог: PASS за 901.5 с (15 мин), 90 замеров через каждые 10 с.**

Что крутилось в каждом цикле: `EncodeScreen` (JPEG 320×180 и PNG), `ParseUITree`
(XML и JSON), `macros.Parse` (YAML), `protocol.Decode`, полный `core.InputHandler`
на tap, и один `tools/list` по MCP раз в 50 мс (на пределе лимита 20 запросов/с).

| Метрика | База (t=10 с) | Конец (после 2×GC) | Разброс за прогон | Дельта |
|---|---|---|---|---|
| Работа | — | 199 849 циклов, 15 831 MCP-запрос | — | — |
| Горутины | 8 | 8 | 8 во всех 90 замерах | **0** |
| Файловые дескрипторы (`/proc/self/fd`) | 10 | 10 | 10 во всех 90 замерах | **0** |
| Heap (после чтения MemStats) | 1.8 MiB | 1.7 MiB | 1.8–3.8 MiB, среднее 2.59 | **−0.1 MiB** |
| RSS (`/proc/self/statm`) | 25.4 MiB | 26.5 MiB | 25.0–28.2 MiB, среднее 27.3 | **+1.1 MiB** |

Утечек нет: горутины и дескрипторы ровно постоянны всё время, heap пилообразный
(аллокации между сборками) и после GC не вырос, RSS вырос на 1 MiB за 15 минут и
200 тыс. циклов — это арена Go-рантайма, а не удержание объектов. Пороги теста
(+8 горутин, +8 дескрипторов, heap ×3 и +64 MiB) пройдены с большим запасом.

## 4. Находки

Обе находки мелкие (отчётность об ошибках), обе вне моей зоны — не чинил.

1. **`parseOASSE` теряет причину отмены.** При обрыве зависшего SSE-потока по
   контексту клиент видит `openai: bad stream event: unexpected end of JSON input`,
   а не обёртку `ctx.Err()`. Вызывающий не может отличить отмену от сломанного сервера.
   Repro: `go test -race ./internal/qa -run 'TestHangingLLMRespectsCancel/stalled_stream_body' -v`.
   Место: `internal/llm/openai.go`, `parseOASSE`.
2. **Лимит открытий потока маскируется под `context canceled`.** Открыв больше
   ~10 потоков за секунду на одного пира, клиент на первом `Write` свежего потока
   получает `context canceled`, хотя сервер прислал reset с кодом `rate_limited`:
   писатель просыпается по отмене контекста раньше, чем видит причину сброса.
   Функционально открытие отклонено правильно, страдает только сообщение.
   Repro: убрать паузу в `TestStreamAbortsOverLink` — падает на `abort 10: write: context canceled`.
   Место: `internal/stream/mux.go`, `streamImpl.write` + `handleOpen`.
