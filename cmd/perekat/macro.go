package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/macros"
)

const macroUsage = `usage: perekat macro <command>

Commands:
  list   [--dir D] [--json]                    show the stored macros
  record <name> [--from FILE] [--device D] [--dir D] [--repeat N]
         [--description TEXT] [--force] [--json]   record steps into a macro
  run <name> [--device D] [--dir D] [--repeat N] [--timeout 30s]
         [--max-steps N] [--max-time 10m] [--dry-run] [--shots DIR]
         [--no-screenshot] [--json]             replay a macro on a device
  export <name> [--dir D] [--format json|yaml] [-o FILE]
  import <file> [--dir D] [--format auto|json|yaml] [--name NAME] [--force] [--json]

Recording reads one step per line (or a whole file with --from):
  tap X Y
  swipe X1 Y1 X2 Y2 [MS]
  type TEXT
  wait_for_text TEXT
  shell COMMAND
  screenshot [PATH]
A step may end in "# timeout 5s" or "# interval 200ms". Lines starting with
# are comments; "done" ends an interactive recording.

A macro file is portable JSON or YAML, so it can be exported on one machine
and imported on another.
`

// macroCommand dispatches "perekat macro ...".
func macroCommand(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, macroUsage)
		return errors.New("macro needs a command")
	}
	switch args[0] {
	case "list":
		return macroList(args[1:])
	case "record":
		return macroRecord(args[1:])
	case "run":
		return macroRun(args[1:])
	case "export":
		return macroExport(args[1:])
	case "import":
		return macroImport(args[1:])
	case "help", "-h", "--help":
		fmt.Print(macroUsage)
		return nil
	default:
		fmt.Fprint(os.Stderr, macroUsage)
		return fmt.Errorf("unknown macro command %q (want list, record, run, export or import)", args[0])
	}
}

// openMacroStore uses the given directory, or the per-user default.
func openMacroStore(dir string) (macros.Store, error) {
	if dir != "" {
		return macros.Store{Dir: dir}, nil
	}
	dir, err := macros.DefaultDir()
	if err != nil {
		return macros.Store{}, err
	}
	return macros.Store{Dir: dir}, nil
}

func macroList(args []string) error {
	fs := flag.NewFlagSet("macro list", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "macro directory (default: perekat's config directory)")
	asJSON := fs.Bool("json", false, "print full macros as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("macro list takes no arguments, got %q", fs.Arg(0))
	}
	store, err := openMacroStore(*dir)
	if err != nil {
		return err
	}
	names, err := store.List()
	if err != nil {
		return err
	}
	loaded := make([]macros.Macro, 0, len(names))
	for _, name := range names {
		m, err := store.Load(name)
		if err != nil {
			fmt.Printf("%s\t(unreadable: %v)\n", name, err)
			continue
		}
		loaded = append(loaded, m)
	}
	if *asJSON {
		data, err := json.MarshalIndent(loaded, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(data))
		return nil
	}
	if len(loaded) == 0 {
		fmt.Println("no macros yet; record one with `perekat macro record <name>`")
		return nil
	}
	for _, m := range loaded {
		device := m.Device
		if device == "" {
			device = "any device"
		}
		repeat := ""
		if m.Repeat > 1 {
			repeat = fmt.Sprintf(", x%d", m.Repeat)
		}
		when := ""
		if !m.CreatedAt.IsZero() {
			when = "\t" + m.CreatedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Printf("%s\t%d step(s)%s\t%s%s\n", m.Name, len(m.Steps), repeat, device, when)
	}
	return nil
}

func macroRecord(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: perekat macro record <name> [--from FILE]")
	}
	name := args[0]
	fs := flag.NewFlagSet("macro record", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "macro directory")
	device := fs.String("device", "", "the device the macro is for")
	repeat := fs.Int("repeat", 0, "how many times a run repeats the macro")
	description := fs.String("description", "", "what the macro does")
	from := fs.String("from", "", "read the steps from this file instead of stdin")
	force := fs.Bool("force", false, "overwrite a macro with the same name")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	store, err := openMacroStore(*dir)
	if err != nil {
		return err
	}
	if _, err := store.Load(name); err == nil && !*force {
		return fmt.Errorf("macro %q already exists; pass --force to overwrite it", name)
	} else if err != nil && !errors.Is(err, macros.ErrNoMacro) {
		return err
	}

	var input io.Reader = os.Stdin
	if *from != "" {
		f, err := os.Open(*from)
		if err != nil {
			return err
		}
		defer f.Close()
		input = f
	}
	steps, err := readRecordSteps(input)
	if err != nil {
		return err
	}
	m := macros.Macro{
		Name:        name,
		Description: *description,
		Device:      *device,
		Repeat:      *repeat,
		CreatedAt:   time.Now().UTC(),
		Steps:       steps,
	}
	if err := store.Save(m); err != nil {
		return err
	}
	if *asJSON {
		return jsonResult(os.Stdout, "macro record", m, nil)
	}
	fmt.Printf("recorded %q: %d step(s) in %s\n", m.Name, len(m.Steps), store.Dir)
	return nil
}

// readRecordSteps reads the recording language until EOF or a "done" line.
func readRecordSteps(r io.Reader) ([]macros.Step, error) {
	interactive := false
	if f, ok := r.(*os.File); ok {
		interactive = term.IsTerminal(int(f.Fd()))
	}
	if interactive {
		fmt.Fprintln(os.Stderr, `type steps, one per line ("done" or Ctrl-D ends): tap 10 20, type hello, wait_for_text OK ...`)
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var steps []macros.Step
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "done" || trimmed == "end" {
			break
		}
		step, ok, err := macros.ParseScriptStep(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if ok {
			steps = append(steps, step)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(steps) == 0 {
		return nil, errors.New(`no steps were recorded; type steps like "tap 10 20" or pass --from FILE`)
	}
	return steps, nil
}

func macroRun(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: perekat macro run <name>")
	}
	name := args[0]
	fs := flag.NewFlagSet("macro run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "macro directory")
	device := fs.String("device", "", "the device to drive (default: the macro's)")
	repeat := fs.Int("repeat", 0, "override how many times the macro repeats")
	timeout := fs.Duration("timeout", macros.DefaultStepTimeout, "timeout of each step without its own")
	maxSteps := fs.Int("max-steps", macros.DefaultMaxSteps, "stop after this many steps (-1: no limit)")
	maxTime := fs.Duration("max-time", macros.DefaultMaxDuration, "stop after this long (-1: no limit)")
	dryRun := fs.Bool("dry-run", false, "check and print the steps without touching a device")
	shots := fs.String("shots", ".", "where failure screenshots and unnamed screenshots go")
	noShot := fs.Bool("no-screenshot", false, "do not take a screenshot when a step fails")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	store, err := openMacroStore(*dir)
	if err != nil {
		return err
	}
	m, err := store.Load(name)
	if err != nil {
		return err
	}
	if *device != "" {
		m.Device = *device
	}
	if *repeat != 0 {
		m.Repeat = *repeat
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if *dryRun {
		if *asJSON {
			return jsonResult(os.Stdout, "macro run", map[string]any{
				"macro": m, "dryRun": true,
				"device": deviceOrAny(m.Device), "repeats": m.Repeats(),
			}, nil)
		}
		fmt.Printf("macro %q: %d step(s), repeat %d, device %s\n", m.Name, len(m.Steps), m.Repeats(), deviceOrAny(m.Device))
		for i, step := range m.Steps {
			bound := ""
			if step.Timeout() > 0 {
				bound = " (timeout " + step.Timeout().String() + ")"
			}
			fmt.Printf("%4d  %s%s\n", i+1, step.Describe(), bound)
		}
		return nil
	}
	if m.Device == "" {
		return errors.New("this macro names no device; pass --device <name> (see `perekat devices`)")
	}
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	runner := macros.NewRunner(ipcDevice{client: client, device: m.Device}, macros.Options{
		StepTimeout:   *timeout,
		MaxSteps:      *maxSteps,
		MaxDuration:   *maxTime,
		ScreenshotDir: *shots,
		NoScreenshot:  *noShot,
	})
	res, err := runner.Run(context.Background(), m)
	if *asJSON {
		outputs := make([]map[string]any, len(res.Outputs))
		for i, out := range res.Outputs {
			outputs[i] = map[string]any{"index": out.Index, "op": out.Op, "output": out.Output}
		}
		return jsonResult(os.Stdout, "macro run", map[string]any{
			"steps": res.Steps, "repeats": res.Repeats,
			"durationMs": res.Duration.Milliseconds(),
			"outputs":    outputs, "screenshot": res.Screenshot,
		}, err)
	}
	for _, out := range res.Outputs {
		if out.Output != "" {
			fmt.Printf("[%d %s] %s\n", out.Index, out.Op, out.Output)
		}
	}
	if err != nil {
		return err
	}
	fmt.Printf("done: %d step(s) in %s\n", res.Steps, res.Duration.Round(time.Millisecond))
	return nil
}

func macroExport(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: perekat macro export <name> [-o FILE]")
	}
	name := args[0]
	fs := flag.NewFlagSet("macro export", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "macro directory")
	formatName := fs.String("format", "json", "json or yaml")
	out := fs.String("o", "", "write here instead of stdout")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	format, err := macros.ParseFormatName(*formatName)
	if err != nil {
		return err
	}
	if format == "" {
		format = macros.FormatJSON
	}
	store, err := openMacroStore(*dir)
	if err != nil {
		return err
	}
	var w io.Writer = os.Stdout
	if *out != "" {
		f, err := os.OpenFile(*out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	return store.Export(name, format, w)
}

func macroImport(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: perekat macro import <file>")
	}
	file := args[0]
	fs := flag.NewFlagSet("macro import", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "", "macro directory")
	formatName := fs.String("format", "auto", "auto, json or yaml")
	name := fs.String("name", "", "store it under this name instead of the one in the document")
	force := fs.Bool("force", false, "overwrite a macro with the same name")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	format, err := macros.ParseFormatName(*formatName)
	if err != nil {
		return err
	}
	var r io.Reader = os.Stdin
	if file != "-" {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	store, err := openMacroStore(*dir)
	if err != nil {
		return err
	}
	m, err := store.Import(r, format)
	if err != nil {
		return err
	}
	if *name != "" {
		m.Name = *name
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if _, err := store.Load(m.Name); err == nil && !*force {
		return fmt.Errorf("macro %q already exists; pass --force to overwrite it", m.Name)
	} else if err != nil && !errors.Is(err, macros.ErrNoMacro) {
		return err
	}
	if err := store.Save(m); err != nil {
		return err
	}
	if *asJSON {
		return jsonResult(os.Stdout, "macro import", m, nil)
	}
	fmt.Printf("imported %q: %d step(s) into %s\n", m.Name, len(m.Steps), store.Dir)
	return nil
}

func deviceOrAny(device string) string {
	if device == "" {
		return "any device"
	}
	return device
}

// ipcDevice drives a device through the perekat daemon, so every step goes
// through the same permission broker as a single gesture.
type ipcDevice struct {
	client *ipc.Client
	device string
}

func (d ipcDevice) gesture(ctx context.Context, g ipc.DeviceGesture) error {
	g.Device = d.device
	return d.client.Gesture(ctx, g)
}

func (d ipcDevice) Tap(ctx context.Context, x, y int) error {
	return d.gesture(ctx, ipc.DeviceGesture{Op: "tap", X: x, Y: y})
}

func (d ipcDevice) Swipe(ctx context.Context, x1, y1, x2, y2 int, duration time.Duration) error {
	ms := int(duration / time.Millisecond)
	if ms <= 0 {
		ms = 300
	}
	return d.gesture(ctx, ipc.DeviceGesture{Op: "swipe", X: x1, Y: y1, X2: x2, Y2: y2, DurationMs: ms})
}

func (d ipcDevice) Type(ctx context.Context, text string) error {
	return d.gesture(ctx, ipc.DeviceGesture{Op: "text", Text: text})
}

func (d ipcDevice) UITree(ctx context.Context) ([]byte, error) {
	answer, err := d.client.UITree(ctx, d.device)
	if err != nil {
		return nil, err
	}
	return answer.Tree, nil
}

// Shell runs a command the device offers through perekat's run interface.
// The interface returns no output, so the step's output is empty.
func (d ipcDevice) Shell(ctx context.Context, command string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", d.client.Run(d.device, command)
}

func (d ipcDevice) Screenshot(ctx context.Context) ([]byte, error) {
	return d.client.ScreenFormat(ctx, d.device, 0, "png", 16<<20)
}
