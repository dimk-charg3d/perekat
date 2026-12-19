# Живая приёмка сквозного пути и гейт, 2026-12-19

Ветка `design/platform-expansion`. Один агент на дереве: все правки волны 1
и фикса координат уже в рабочей копии. Задача прохода: полный гейт, затем
живой сценарий `screen → gesture → screen` на подключённом планшете
`R5GLA1P9T2M` (ADB), и честная запись того, что удалось и что нет.

Окружение: Go 1.27.4 (linux/amd64), Android SDK build-tools 37.0.0,
`adb` лежит в `~/Android/Sdk/platform-tools/adb` и **не** в `PATH`.

## Результат гейта

Все шесть команд задания прошли на итоговом дереве, чинить было нечего.

| Команда | Результат | Ключевое |
|---|---|---|
| `go vet ./internal/... ./cmd/...` | **PASS** (exit 0) | без замечаний |
| `go test -race ./internal/adb/... ./internal/llm/... ./internal/ipc/... ./internal/mcp/... ./internal/core/... -count=1` | **PASS** (exit 0) | `adb`, `llm`, `ipc`, `mcp`, `core` — все `ok` |
| `go test -tags phone ./internal/desktop ./internal/input ./internal/phone ./internal/phonehost` | **PASS** (exit 0) | `desktop`, `input`, `phone`, `phonehost` — все `ok` |
| `GOOS=windows go build ./cmd/... ./internal/...` | **PASS** (exit 0) | кросс-сборка без ошибок |
| `bash android/build.sh` | **PASS** (exit 0) | `built bin/perekat.apk`, `apksigner verify` прошёл |
| `make install` | **PASS** (exit 0) | `bin/perekat`, `bin/perekat-gui` и `.desktop` в `~/.local` |

Повторов не потребовалось: ни одна команда не упала.

## Живой сценарий на R5GLA1P9T2M

Устройство подключено (`adb devices` → `R5GLA1P9T2M device`; рядом ещё
`emulator-5554`).

| Шаг | Команда | Результат |
|---|---|---|
| 1 | `adb -s R5GLA1P9T2M install -r bin/perekat.apk` | **PASS**: `Performing Incremental Install … Success` (672 ms) |
| 2 | `perekat daemon` без `PEREKAT_ADB` | **PASS**: старый демон был запущен вручную с `PEREKAT_ADB=…`; остановлен и перезапущен чистым окружением (`env -u PEREKAT_ADB`). `which adb` → не найден, `PATH` без platform-tools, и всё же захват и жесты работают — значит `adb.Locate()` нашёл `~/Android/Sdk/platform-tools/adb` сам. |
| 3 | `perekat agent policy` | было `workspace`; `perekat gesture … tap` → `needs_interactive: controlling a device needs the interactive profile` (exit 1). Затем `perekat agent policy interactive`, и жест разрешён после одобрения. |
| 4 | `perekat screen adb:R5GLA1P9T2M -o /tmp/live_1.png` | **PASS**: валидный PNG 1600×2560 RGBA, 21707 байт |
| 5 | `perekat gesture adb:R5GLA1P9T2M swipe 500 1800 500 400 300` | **PASS** (exit 0) после одобрения `allow_15m` (approval `a_b0a235a507a7fad89e6205dc`); экран устройства действительно отреагировал: фокус окна сменился `NotificationShade → Bouncer` |
| 6 | `perekat screen adb:R5GLA1P9T2M -o /tmp/live_2.png` | **PNG валиден, но визуального различия доказать нельзя**: см. BLOCKED ниже. Оба снимка 21707 байт, `sha256 4958a577…`, попиксельная разница `AE = 0` |
| 7 | `perekat gesture adb:R5GLA1P9T2M ui_tree` | **PASS**: 25028 байт XML от `com.android.systemui` — реальное дерево keyguard (`keyguard_security_container`, `keyguard_arrow_view`, стрелки…) |
| 8 | диалог MediaProjection | не понадобился: путь `adb:<serial>` снимает экран через `adb exec-out screencap` и шлёт касания через `adb shell input`, а не через внутренний захват приложения |

### BLOCKED: различие кадров после свайпа на планшете

Планшет заперт надёжной блокировкой: `locksettings verify` →
`User has a lock credential`; `dumpsys window` → `mDreamingLockscreen=true`,
`mCurrentFocus=… Bouncer`; после `KEYCODE_WAKEUP` и `wm dismiss-keyguard`
экран остаётся на `Bouncer`. Пароль/ПИН я не знаю и спрашивать его нельзя.

Снимки планшета при этом **чёрные**: дисплей включён (`mState=ON`), но
содержимое keyguard защищено (FLAG_SECURE), поэтому `screencap` отдаёт
пустой чёрный кадр. Свайп меняет состояние (фокус окна меняется), но не
пиксели снимка. Пока планшет не разблокируют вручную, требование «PNG
реально различаются после свайпа» на нём не проверяемо.

Чтобы закрыть: разблокировать планшет и повторить шаги 4–6.

### Контрольная проверка того же пути на emulator-5554

Чтобы доказать, что путь `screen → gesture → screen` вообще даёт разные
кадры (и что разница выше именно из-за блокировки, а не из-за кода), тот же
сценарий прогнан на разблокированном эмуляторе через тот же демон:

```
perekat screen adb:emulator-5554 -o /tmp/emu_s1.png
perekat gesture adb:emulator-5554 swipe 540 1500 540 500 400
perekat screen adb:emulator-5554 -o /tmp/emu_s2.png
```

- `/tmp/emu_s1.png` 104728 байт, `sha256 ddccff5f…`
- `/tmp/emu_s2.png` 137316 байт, `sha256 2047e544…`
- попиксельная разница: `AE = 62326.5`, bounding box `996x1815+42+105`
  (прокрутился весь список настроек).

Это не подмена планшета: живая приёмка на R5GLA1P9T2M сделана настолько,
насколько позволяет блокировка, а здесь проверен только визуальный дифф.

## Вывод

Путь на железе рабочий: APK ставится, демон сам находит adb из SDK,
политика честно отказывает в жесте на `workspace` и требует одобрения на
`interactive`, снимок экрана, свайп и UI-дерево доходят до планшета.
Не закрыт один пункт приёмки — визуальная разница кадров на планшете, из-за
его блокировки.
