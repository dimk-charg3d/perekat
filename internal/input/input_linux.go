//go:build linux && !phone

package input

import (
	"bytes"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/charg3d/perekat/internal/pointer"
)

// Capture reads evdev devices directly and injection goes through uinput, so
// both work the same under any compositor. Both need access to /dev/input and
// /dev/uinput, which membership in the "input" group grants.

const virtualName = "perekat virtual mouse"

const (
	evSyn = 0x00
	evKey = 0x01
	evRel = 0x02
	evAbs = 0x03

	relX      = 0x00
	relY      = 0x01
	relHWheel = 0x06
	relWheel  = 0x08

	relWheelHiRes  = 0x0b
	relHWheelHiRes = 0x0c

	absX = 0x00
	absY = 0x01

	btnLeft       = 0x110
	btnRight      = 0x111
	btnMiddle     = 0x112
	btnSide       = 0x113
	btnExtra      = 0x114
	btnToolFinger = 0x145

	uiDevCreate = 0x5501
	uiDevSetup  = 0x405c5503
	uiSetEvBit  = 0x40045564
	uiSetKeyBit = 0x40045565
	uiSetRelBit = 0x40045566
	evIOCGrab   = 0x40044590

	busVirtual = 0x06

	// touchpadSpan is how many pixels a swipe across the whole touchpad moves.
	touchpadSpan = 1200
)

var buttonCodes = map[uint16]string{
	btnLeft:   "left",
	btnRight:  "right",
	btnMiddle: "middle",
	btnSide:   "back",
	btnExtra:  "forward",
}

type rawEvent struct {
	Time  syscall.Timeval
	Type  uint16
	Code  uint16
	Value int32
}

const rawEventSize = int(unsafe.Sizeof(rawEvent{}))

func ioctl(f *os.File, req uintptr, arg uintptr) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	err = rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
	})
	if err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// evIOCGBit builds the request that reads the capability bits of one event type.
func evIOCGBit(ev, size uintptr) uintptr { return 0x80000000 | size<<16 | 'E'<<8 | (0x20 + ev) }
func evIOCGName(size uintptr) uintptr    { return 0x80000000 | size<<16 | 'E'<<8 | 0x06 }
func evIOCGAbs(axis uintptr) uintptr     { return 0x80184540 + axis }

type uinputInjector struct {
	mu sync.Mutex
	f  *os.File
	// scroll and hscroll hold fine wheel movement short of a notch.
	scroll, hscroll int
}

// NewInjector creates a virtual mouse.
func NewInjector() (Injector, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	setup := struct {
		Bustype, Vendor, Product, Version uint16
		Name                              [80]byte
		FFEffectsMax                      uint32
	}{Bustype: busVirtual, Vendor: 0x1209, Product: 0x7065, Version: 1}
	copy(setup.Name[:], virtualName)

	steps := []struct{ req, arg uintptr }{
		{uiSetEvBit, evKey}, {uiSetEvBit, evRel},
		{uiSetKeyBit, btnLeft}, {uiSetKeyBit, btnRight}, {uiSetKeyBit, btnMiddle},
		{uiSetKeyBit, btnSide}, {uiSetKeyBit, btnExtra},
		{uiSetRelBit, relX}, {uiSetRelBit, relY}, {uiSetRelBit, relWheel}, {uiSetRelBit, relHWheel},
		{uiSetRelBit, relWheelHiRes}, {uiSetRelBit, relHWheelHiRes},
	}
	// Every key of a keyboard, for a keyboard shared with another computer;
	// the kernel repeats the ones held down.
	steps = append(steps, struct{ req, arg uintptr }{uiSetEvBit, evRep})
	for code := 1; code <= maxKey; code++ {
		steps = append(steps, struct{ req, arg uintptr }{uiSetKeyBit, uintptr(code)})
	}
	steps = append(steps,
		struct{ req, arg uintptr }{uiDevSetup, uintptr(unsafe.Pointer(&setup))},
		struct{ req, arg uintptr }{uiDevCreate, 0},
	)
	for _, s := range steps {
		if err := ioctl(f, s.req, s.arg); err != nil {
			f.Close()
			return nil, err
		}
	}
	return &uinputInjector{f: f}, nil
}

func (u *uinputInjector) Inject(e Event) error {
	evs := make([]rawEvent, 0, 6)
	add := func(typ, code uint16, value int) {
		if value != 0 || typ == evSyn || typ == evKey {
			evs = append(evs, rawEvent{Type: typ, Code: code, Value: int32(value)})
		}
	}
	add(evRel, relX, e.DX)
	add(evRel, relY, e.DY)
	add(evRel, relWheel, e.Wheel)
	add(evRel, relHWheel, e.HWheel)
	if e.Scroll != 0 || e.HScroll != 0 {
		// Fine movement for programs that scroll smoothly, and whole notches,
		// as they add up, for those that do not.
		add(evRel, relWheelHiRes, e.Scroll)
		add(evRel, relHWheelHiRes, e.HScroll)
		u.scroll += e.Scroll
		u.hscroll += e.HScroll
		add(evRel, relWheel, u.scroll/120)
		add(evRel, relHWheel, u.hscroll/120)
		u.scroll %= 120
		u.hscroll %= 120
	}
	for code, name := range buttonCodes {
		if name == e.Button {
			pressed := 0
			if e.Pressed {
				pressed = 1
			}
			add(evKey, code, pressed)
		}
	}
	if e.Text != "" {
		// Typing text needs the layout worked out; wtype does that.
		go exec.Command("wtype", "--", e.Text).Run()
	}
	if e.Code > 0 && e.Code <= maxKey {
		pressed := 0
		if e.Pressed {
			pressed = 1
		}
		add(evKey, uint16(e.Code), pressed)
	}
	if code, ok := Keys[e.Key]; ok {
		add(evKey, code, 1)
		add(evSyn, 0, 0)
		add(evKey, code, 0)
	}
	if len(evs) == 0 {
		return nil
	}
	add(evSyn, 0, 0)

	u.mu.Lock()
	defer u.mu.Unlock()
	_, err := u.f.Write(unsafe.Slice((*byte)(unsafe.Pointer(&evs[0])), len(evs)*rawEventSize))
	return err
}

func (u *uinputInjector) Close() error {
	return u.f.Close()
}

type deviceKind int

const (
	kindNone deviceKind = iota
	kindMouse
	kindTouchpad
	kindKeyboard
)

const (
	evRep = 0x14
	// maxKey is the last code of a keyboard key; above it come buttons.
	maxKey   = 248
	keyA     = 30
	keyEnter = 28
)

// StartCapture takes exclusive hold of every mouse, touchpad and keyboard, so
// they stop acting on this machine, and reports what they do to emit. The
// returned function gives the devices back. escape is called when the left
// Ctrl is pressed twice quickly: the way out that needs nothing but the
// keyboard.
func StartCapture(emit func(Event), escape func()) (stop func(), err error) {
	paths, _ := filepath.Glob("/dev/input/event*")
	var files []*os.File
	var lastErr error
	for _, path := range paths {
		f, err := os.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			lastErr = err
			continue
		}
		kind, scale := classify(f)
		if kind == kindNone {
			f.Close()
			continue
		}
		if err := ioctl(f, evIOCGrab, 1); err != nil {
			lastErr = err
			f.Close()
			continue
		}
		files = append(files, f)
		if kind == kindKeyboard {
			go readKeyboard(f, emit, escape)
			continue
		}
		go readDevice(f, kind, scale, emit)
	}
	if len(files) == 0 {
		if lastErr != nil {
			return nil, errors.Join(errors.New("no mouse could be captured (is the user in the input group?)"), lastErr)
		}
		return nil, errors.New("no mouse found")
	}
	return func() {
		for _, f := range files {
			f.Close()
		}
	}, nil
}

func hasBit(bits []byte, n int) bool {
	return n/8 < len(bits) && bits[n/8]&(1<<(n%8)) != 0
}

// classify tells mice and touchpads from other devices. For a touchpad it also
// returns the factor that turns its coordinates into pixels.
func classify(f *os.File) (deviceKind, float64) {
	var name [80]byte
	ioctl(f, evIOCGName(uintptr(len(name))), uintptr(unsafe.Pointer(&name[0])))
	if string(bytes.TrimRight(name[:], "\x00")) == virtualName {
		return kindNone, 0
	}

	var keys [96]byte
	ioctl(f, evIOCGBit(evKey, uintptr(len(keys))), uintptr(unsafe.Pointer(&keys[0])))
	if hasBit(keys[:], btnToolFinger) {
		var info struct{ Value, Min, Max, Fuzz, Flat, Res int32 }
		if err := ioctl(f, evIOCGAbs(absX), uintptr(unsafe.Pointer(&info))); err != nil || info.Max <= info.Min {
			return kindNone, 0
		}
		return kindTouchpad, touchpadSpan / float64(info.Max-info.Min)
	}

	var rel [8]byte
	ioctl(f, evIOCGBit(evRel, uintptr(len(rel))), uintptr(unsafe.Pointer(&rel[0])))
	if hasBit(rel[:], relX) && hasBit(rel[:], relY) && hasBit(keys[:], btnLeft) {
		return kindMouse, 0
	}
	if hasBit(keys[:], keyA) && hasBit(keys[:], keyEnter) {
		return kindKeyboard, 0
	}
	return kindNone, 0
}

func readKeyboard(f *os.File, emit func(Event), escape func()) {
	var watch escapeWatch
	buf := make([]byte, rawEventSize*64)
	for {
		n, err := f.Read(buf)
		if err != nil {
			return
		}
		for off := 0; off+rawEventSize <= n; off += rawEventSize {
			ev := (*rawEvent)(unsafe.Pointer(&buf[off]))
			if ev.Type != evKey || ev.Code > maxKey {
				continue
			}
			if watch.key(int(ev.Code), ev.Value != 0) && escape != nil {
				// Let the key go on the other machine before leaving it.
				emit(Event{Code: int(ev.Code), Pressed: false})
				escape()
				continue
			}
			emit(Event{Code: int(ev.Code), Pressed: ev.Value != 0})
		}
	}
}

// Touchpad geometry of a gesture, in pixels and time.
const (
	tapTime   = 230 * time.Millisecond
	tapTravel = 14.0
	// dragWait is how long a tap keeps the button down, waiting for the
	// finger to come back and drag.
	dragWait = 180 * time.Millisecond
	// scrollUnits is how much fine wheel movement a pixel of two-finger
	// travel gives; 120 make a notch.
	scrollUnits = 3.0
)

const (
	btnTouch         = 0x14a
	btnToolDoubleTap = 0x14d
	btnToolTripleTap = 0x14e
	btnToolQuadTap   = 0x14f
)

// readDevice turns what a mouse or a touchpad reports into events. For a
// touchpad it does what the system would have done had the touchpad not
// been taken away from it: one finger moves the pointer, a tap clicks, two
// fingers scroll and tap for the right button, three tap for the middle
// one, and a tap followed by a touch drags.
func readDevice(f *os.File, kind deviceKind, scale float64, emit func(Event)) {
	var (
		buf              = make([]byte, rawEventSize*64)
		mouseX, mouseY   float64 // what a mouse moved since the last report
		wheel            Event
		lastX, lastY     int32
		haveX, haveY     bool
		padX, padY       float64 // what a finger moved since the last report
		fracX, fracY     float64 // movement not yet sent, less than a pixel
		scrollX, scrollY float64
		lastReport       time.Time

		tools    = map[uint16]bool{}
		touching bool
		downAt   time.Time
		travel   float64
		most     int
		pressed  int // physical buttons held
		dragging bool
		release  *time.Timer // lets go of the button a tap pressed
		natural  = pointer.Option("input:touchpad:natural_scroll") != 0
	)
	fingers := func() int {
		switch {
		case tools[btnToolQuadTap]:
			return 4
		case tools[btnToolTripleTap]:
			return 3
		case tools[btnToolDoubleTap]:
			return 2
		case tools[btnToolFinger]:
			return 1
		}
		return 0
	}
	click := func(button string, down bool) { emit(Event{Button: button, Pressed: down}) }
	move := func(dx, dy float64, now time.Time) {
		dt := now.Sub(lastReport)
		lastReport = now
		ax, ay := accelerate(dx, dy, dt)
		fracX += ax
		fracY += ay
		ix, iy := int(fracX), int(fracY)
		fracX -= float64(ix)
		fracY -= float64(iy)
		if ix != 0 || iy != 0 {
			emit(Event{DX: ix, DY: iy})
		}
	}
	for {
		n, err := f.Read(buf)
		if err != nil {
			return
		}
		for off := 0; off+rawEventSize <= n; off += rawEventSize {
			ev := (*rawEvent)(unsafe.Pointer(&buf[off]))
			switch ev.Type {
			case evRel:
				switch ev.Code {
				case relX:
					mouseX += float64(ev.Value)
				case relY:
					mouseY += float64(ev.Value)
				case relWheel:
					wheel.Wheel += int(ev.Value)
				case relHWheel:
					wheel.HWheel += int(ev.Value)
				}
			case evKey:
				if name, ok := buttonCodes[ev.Code]; ok && ev.Value != 2 {
					if ev.Value == 1 {
						pressed++
					} else if pressed > 0 {
						pressed--
					}
					click(name, ev.Value == 1)
					continue
				}
				if kind != kindTouchpad {
					continue
				}
				switch ev.Code {
				case btnToolFinger, btnToolDoubleTap, btnToolTripleTap, btnToolQuadTap:
					tools[ev.Code] = ev.Value != 0
					most = max(most, fingers())
					// Another finger landing moves the reported position: start
					// measuring again, so the pointer does not jump.
					haveX, haveY = false, false
				case btnTouch:
					haveX, haveY = false, false
					if ev.Value != 0 {
						touching, downAt, travel, most = true, time.Now(), 0, fingers()
						// A touch right after a tap takes over the button the tap
						// is still holding down: that is a drag.
						if release != nil && release.Stop() {
							dragging = true
						}
						release = nil
						continue
					}
					touching = false
					wasTap := time.Since(downAt) < tapTime && travel < tapTravel && pressed == 0
					if dragging {
						dragging = false
						click("left", false)
						if wasTap {
							// Two taps in a row: a double click.
							click("left", true)
							click("left", false)
						}
						continue
					}
					if !wasTap {
						continue
					}
					switch most {
					case 1:
						click("left", true)
						release = time.AfterFunc(dragWait, func() { click("left", false) })
					case 2:
						click("right", true)
						click("right", false)
					case 3:
						click("middle", true)
						click("middle", false)
					}
				}
			case evAbs:
				if kind != kindTouchpad {
					continue
				}
				switch ev.Code {
				case absX:
					if haveX {
						padX += float64(ev.Value-lastX) * scale
					}
					lastX, haveX = ev.Value, true
				case absY:
					if haveY {
						padY += float64(ev.Value-lastY) * scale
					}
					lastY, haveY = ev.Value, true
				}
			case evSyn:
				now := time.Now()
				if mouseX != 0 || mouseY != 0 {
					move(mouseX, mouseY, now)
					mouseX, mouseY = 0, 0
				}
				if wheel != (Event{}) {
					emit(wheel)
					wheel = Event{}
				}
				if padX == 0 && padY == 0 {
					continue
				}
				dx, dy := padX, padY
				padX, padY = 0, 0
				if !touching {
					continue
				}
				travel += math.Abs(dx) + math.Abs(dy)
				if fingers() >= 2 && pressed == 0 && !dragging {
					// Two fingers scroll. With natural scrolling the page
					// follows the fingers; otherwise it goes the other way.
					if natural {
						dx, dy = -dx, -dy
					}
					scrollX += dx * scrollUnits
					scrollY -= dy * scrollUnits
					sx, sy := int(scrollX), int(scrollY)
					scrollX -= float64(sx)
					scrollY -= float64(sy)
					if sx != 0 || sy != 0 {
						emit(Event{HScroll: sx, Scroll: sy})
					}
					continue
				}
				move(dx, dy, now)
			}
		}
	}
}

// Supported says whether this build can capture and replay mouse input.
const Supported = true
