package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/swarm"
)

// batchTimeout bounds one device, not the whole run.
const batchTimeout = 30 * time.Second

const batchUsage = `usage: perekat batch <operation> [flags] [arguments]

One thing on every selected adb device at once. Devices run in parallel, each
with its own timeout, and one device's failure does not stop the rest.

Operations:
  devices                   list adb devices with their aliases and tags
  status                    read the battery, the model and the screen size
  run <command...>          run a safe read-only shell command
  sync <local> <remote>     push a file to every device; --pull fetches instead
  screen [-o dir]           take a screenshot on every device
  alias [name [serial|-]]   show, set or remove a device alias
  tag [tag [device...|-]]    show, set or remove a device tag

Selection, for status, run, sync and screen:
  -d, --device NAME         a device by alias, tag, serial, serial prefix or
                            model (repeatable, comma-separated); default is
                            every usable device
  -t, --tag TAG             select a tag (repeatable)
      --all                 every usable device, even when -d is also given
      --limit N             run at most N devices at once (default: all)
      --timeout D           give each device D to finish (default 30s)
      --json                print one JSON report instead of a table

The safe commands are getprop, dumpsys (battery, input, display, meminfo,
cpuinfo, power, wifi), wm size, wm density, df and uptime. Flags come before
the command.

Examples:
  perekat batch status
  perekat batch run -d home,tablet getprop ro.product.model
  perekat batch screen -t pixel -o /tmp/shots --timeout 20s
  perekat batch sync ./app.apk /data/local/tmp/app.apk
  perekat batch alias home R58M123456B
  perekat batch tag lab home tablet
`

// batchConfig keeps what a run needs apart from the process: tests set a fake
// adb and a temporary settings file.
type batchConfig struct {
	// ADBPath is the adb program; empty means adb.Locate.
	ADBPath string
	// SettingsPath is the settings file with aliases and tags.
	SettingsPath string
	Stdout       io.Writer
	Stderr       io.Writer
}

func (c batchConfig) stdout() io.Writer {
	if c.Stdout == nil {
		return io.Discard
	}
	return c.Stdout
}

func (c batchConfig) stderr() io.Writer {
	if c.Stderr == nil {
		return io.Discard
	}
	return c.Stderr
}

// batchCommand runs "perekat batch" with the process's adb and settings.
func batchCommand(args []string) error {
	settingsPath, err := batchSettingsPath()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runBatch(ctx, batchConfig{SettingsPath: settingsPath, Stdout: os.Stdout, Stderr: os.Stderr}, args)
}

// batchSettingsPath is where aliases and tags live: next to the daemon's
// settings, so a person finds one configuration directory.
func batchSettingsPath() (string, error) {
	dir, err := identity.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "devices.json"), nil
}

// runBatch dispatches one batch operation.
func runBatch(ctx context.Context, cfg batchConfig, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(cfg.stdout(), batchUsage)
		return nil
	}
	if cfg.SettingsPath == "" {
		return errors.New("batch needs a settings file for device aliases and tags")
	}
	op, rest := args[0], args[1:]
	reg, err := swarm.OpenRegistry(cfg.SettingsPath)
	if err != nil {
		return err
	}
	client := &adb.Client{Path: cfg.ADBPath}
	manager := adb.NewManager(client)
	runner := &swarm.Runner{Path: cfg.ADBPath}
	switch op {
	case "devices":
		return batchDevices(ctx, cfg, reg, manager, rest)
	case "alias":
		return batchAlias(cfg, reg, rest)
	case "tag":
		return batchTag(cfg, reg, rest)
	case "status", "run", "sync", "screen":
		return batchJob(ctx, cfg, reg, manager, client, runner, op, rest)
	}
	return fmt.Errorf("unknown batch operation %q (want devices, status, run, sync, screen, alias or tag)", op)
}

// listFlag collects a repeatable, comma-separated flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part != "" {
			*l = append(*l, part)
		}
	}
	return nil
}

// batchFlags are the selection and output flags every job shares.
type batchFlags struct {
	devices listFlag
	tags    listFlag
	all     bool
	limit   int
	timeout time.Duration
	json    bool
}

func (f *batchFlags) register(fs *flag.FlagSet) {
	fs.Var(&f.devices, "device", "a device by alias, tag, serial, serial prefix or model (repeatable)")
	fs.Var(&f.devices, "d", "shorthand for --device")
	fs.Var(&f.tags, "tag", "select a tag (repeatable)")
	fs.Var(&f.tags, "t", "shorthand for --tag")
	fs.BoolVar(&f.all, "all", false, "every usable device, even when -d is also given")
	fs.IntVar(&f.limit, "limit", 0, "run at most N devices at once; 0 is all")
	fs.DurationVar(&f.timeout, "timeout", batchTimeout, "how long one device may take; 0 is no limit")
	fs.BoolVar(&f.json, "json", false, "print one JSON report")
}

func newBatchFlagSet(cfg batchConfig, name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(cfg.stderr())
	return fs
}

// batchReport is the --json shape of a job.
type batchReport struct {
	Version    int            `json:"version"`
	Operation  string         `json:"operation"`
	StartedAt  time.Time      `json:"startedAt"`
	DurationMS int64          `json:"durationMs"`
	OK         int            `json:"ok"`
	Failed     int            `json:"failed"`
	Devices    []swarm.Result `json:"devices"`
}

func newBatchReport(op string, start time.Time, results []swarm.Result) batchReport {
	if results == nil {
		results = []swarm.Result{}
	}
	ok, failed := swarm.Counts(results)
	return batchReport{
		Version: 1, Operation: op, StartedAt: start.UTC(),
		DurationMS: time.Since(start).Milliseconds(),
		OK:         ok, Failed: failed, Devices: results,
	}
}

// reportError turns device failures into a non-zero exit without hiding the
// details already printed.
func reportError(results []swarm.Result) error {
	ok, failed := swarm.Counts(results)
	if failed == 0 {
		return nil
	}
	return fmt.Errorf("%d of %d device(s) failed", failed, ok+failed)
}

// batchJob runs status, run, sync or screen on the selected devices.
func batchJob(ctx context.Context, cfg batchConfig, reg *swarm.Registry, manager *adb.Manager, client *adb.Client, runner *swarm.Runner, op string, args []string) error {
	fs := newBatchFlagSet(cfg, "batch "+op)
	var flags batchFlags
	flags.register(fs)
	var (
		screenDir string
		screenW   int
		format    string
		pull      bool
	)
	switch op {
	case "screen":
		fs.StringVar(&screenDir, "o", ".", "directory for the screenshots")
		fs.IntVar(&screenW, "width", 0, "the widest picture in pixels; 0 is the default")
		fs.StringVar(&format, "format", "png", "png or jpeg")
	case "sync":
		fs.BoolVar(&pull, "pull", false, "fetch from the device instead of pushing")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if flags.limit < 0 {
		return errors.New("limit must not be negative")
	}
	if flags.timeout < 0 {
		return errors.New("timeout must not be negative")
	}

	var command []string
	var local, remote string
	switch op {
	case "run":
		command = fs.Args()
		if len(command) == 0 {
			return errors.New("usage: perekat batch run [flags] <command...>")
		}
		if err := swarm.SafeShell(command); err != nil {
			return err
		}
	case "sync":
		if fs.NArg() != 2 {
			return errors.New("usage: perekat batch sync [flags] <local> <remote>")
		}
		local, remote = fs.Arg(0), fs.Arg(1)
		if err := checkBatchSyncPaths(local, remote, pull); err != nil {
			return err
		}
	default:
		if fs.NArg() != 0 {
			return fmt.Errorf("unexpected argument %q", fs.Arg(0))
		}
	}
	if op == "screen" {
		format = strings.ToLower(format)
		if format == "jpg" {
			format = "jpeg"
		}
		if format != "png" && format != "jpeg" {
			return fmt.Errorf("unknown format %q (want png or jpeg)", format)
		}
		if screenW < 0 {
			return errors.New("width must not be negative")
		}
	}

	devices, err := reg.Select(ctx, manager, swarm.Selection{All: flags.all, Devices: flags.devices, Tags: flags.tags})
	if err != nil {
		return err
	}
	jobs := make([]swarm.Job, len(devices))
	for i, d := range devices {
		jobs[i] = swarm.Job{Serial: d.Serial, Alias: reg.AliasFor(d.Serial), Model: d.Model}
	}

	start := time.Now()
	results := swarm.Run(ctx, jobs, swarm.Options{Limit: flags.limit, Timeout: flags.timeout}, func(ctx context.Context, job swarm.Job) (swarm.Result, error) {
		switch op {
		case "status":
			return batchDeviceStatus(ctx, runner, job)
		case "run":
			return runBatchCommand(ctx, runner, job, command)
		case "sync":
			return syncBatchFile(ctx, runner, job, local, remote, pull)
		case "screen":
			return captureBatchScreen(ctx, client, job, screenDir, screenW, format)
		}
		return swarm.Result{}, fmt.Errorf("unknown batch operation %q", op)
	})

	if flags.json {
		if err := writeBatchJSON(cfg.stdout(), newBatchReport(op, start, results)); err != nil {
			return err
		}
		return reportError(results)
	}
	printBatchTable(cfg, results)
	printBatchOutputs(cfg, op, results)
	return reportError(results)
}

// newBatchTabWriter returns the aligned table writer the batch commands share.
func newBatchTabWriter(cfg batchConfig) *tabwriter.Writer {
	return tabwriter.NewWriter(cfg.stdout(), 0, 0, 2, ' ', 0)
}

// printBatchTable is the one-line-per-device view.
func printBatchTable(cfg batchConfig, results []swarm.Result) {
	w := newBatchTabWriter(cfg)
	fmt.Fprintln(w, "DEVICE\tRESULT\tTIME")
	for _, r := range results {
		name := r.Serial
		if r.Alias != "" {
			name = r.Alias + " (" + r.Serial + ")"
		}
		outcome := r.Summary
		switch {
		case !r.OK && outcome != "":
			outcome = outcome + " · FAILED: " + r.Error
		case !r.OK:
			outcome = "FAILED: " + r.Error
		case outcome == "":
			outcome = "ok"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", name, batchLine(outcome), formatBatchMS(r.DurationMS))
	}
	w.Flush()
}

// printBatchOutputs shows what run and sync printed, per device.
func printBatchOutputs(cfg batchConfig, op string, results []swarm.Result) {
	if op != "run" && op != "sync" {
		return
	}
	for _, r := range results {
		out := strings.TrimRight(r.Output, "\n")
		if out == "" {
			continue
		}
		fmt.Fprintf(cfg.stdout(), "\n== %s ==\n%s\n", r.Serial, out)
	}
}

// batchLine clips a summary to one short line.
func batchLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	return batchClip(s, 120)
}

// batchClip keeps at most n runes, so a UTF-8 character is never cut in half.
func batchClip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func formatBatchMS(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).String()
}

// writeBatchJSON prints one indented JSON value.
func writeBatchJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// sortedBatchKeys returns a map's keys in order.
func sortedBatchKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
