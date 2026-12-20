package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/swarm"
)

// batchBattery is the part of `dumpsys battery` a person cares about.
type batchBattery struct {
	Level        int     `json:"level"`
	Scale        int     `json:"scale,omitempty"`
	Status       string  `json:"status"`
	Charging     bool    `json:"charging"`
	PoweredBy    string  `json:"poweredBy,omitempty"`
	TemperatureC float64 `json:"temperatureC,omitempty"`
	Health       string  `json:"health,omitempty"`
	Present      bool    `json:"present"`
}

// batchScreenSize is what `wm size` reports.
type batchScreenSize struct {
	Width      int  `json:"width"`
	Height     int  `json:"height"`
	Overridden bool `json:"overridden"`
}

// batchStatusDetail is the --json detail of one device's status.
type batchStatusDetail struct {
	Model        string           `json:"model,omitempty"`
	Battery      *batchBattery    `json:"battery,omitempty"`
	Screen       *batchScreenSize `json:"screen,omitempty"`
	ModelError   string           `json:"modelError,omitempty"`
	BatteryError string           `json:"batteryError,omitempty"`
	ScreenError  string           `json:"screenError,omitempty"`
}

// batchDeviceStatus reads the battery, the model and the screen size of a device.
// A probe that fails is recorded in the detail, and the others still run.
func batchDeviceStatus(ctx context.Context, runner *swarm.Runner, job swarm.Job) (swarm.Result, error) {
	var detail batchStatusDetail
	var problems []string

	if out, err := runner.Shell(ctx, job.Serial, "dumpsys", "battery"); err != nil {
		detail.BatteryError = err.Error()
		problems = append(problems, "battery: "+err.Error())
	} else if b, err := parseBatchBattery(out); err != nil {
		detail.BatteryError = err.Error()
		problems = append(problems, "battery: "+err.Error())
	} else {
		detail.Battery = b
	}

	if out, err := runner.Shell(ctx, job.Serial, "getprop", "ro.product.model"); err != nil {
		detail.ModelError = err.Error()
		problems = append(problems, "model: "+err.Error())
	} else {
		detail.Model = strings.TrimSpace(string(out))
	}

	if out, err := runner.Shell(ctx, job.Serial, "wm", "size"); err != nil {
		detail.ScreenError = err.Error()
		problems = append(problems, "screen: "+err.Error())
	} else if screen, err := parseBatchScreenSize(out); err != nil {
		detail.ScreenError = err.Error()
		problems = append(problems, "screen: "+err.Error())
	} else {
		detail.Screen = screen
	}

	res := swarm.Result{Summary: batchStatusSummary(detail), Detail: detail}
	if len(problems) > 0 {
		return res, errors.New(strings.Join(problems, "; "))
	}
	return res, nil
}

// batchStatusSummary is the table line for a status.
func batchStatusSummary(d batchStatusDetail) string {
	var parts []string
	if d.Battery != nil {
		line := fmt.Sprintf("battery %d%%", d.Battery.Level)
		if d.Battery.Status != "" {
			line += " " + d.Battery.Status
		}
		parts = append(parts, line)
	}
	if d.Screen != nil {
		parts = append(parts, fmt.Sprintf("%dx%d", d.Screen.Width, d.Screen.Height))
	}
	if d.Model != "" {
		parts = append(parts, d.Model)
	}
	if len(parts) == 0 {
		return "no status"
	}
	return strings.Join(parts, " · ")
}

// batchBatteryStatuses maps the `status:` number of dumpsys to a word.
var batchBatteryStatuses = map[int]string{1: "unknown", 2: "charging", 3: "discharging", 4: "not charging", 5: "full"}

// batchBatteryHealth maps the `health:` number of dumpsys to a word.
var batchBatteryHealth = map[int]string{1: "unknown", 2: "good", 3: "overheat", 4: "dead", 5: "over voltage", 6: "failure", 7: "cold"}

// parseBatchBattery reads `dumpsys battery`.
func parseBatchBattery(out []byte) (*batchBattery, error) {
	b := &batchBattery{Level: -1}
	var powers []string
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		number, _ := strconv.Atoi(value)
		switch key {
		case "level":
			b.Level = number
		case "scale":
			b.Scale = number
		case "status":
			b.Status = batchBatteryStatuses[number]
		case "health":
			b.Health = batchBatteryHealth[number]
		case "present":
			b.Present = value == "true"
		case "temperature":
			b.TemperatureC = float64(number) / 10
		case "ac powered":
			if value == "true" {
				powers = append(powers, "ac")
			}
		case "usb powered":
			if value == "true" {
				powers = append(powers, "usb")
			}
		case "wireless powered":
			if value == "true" {
				powers = append(powers, "wireless")
			}
		}
	}
	if b.Level < 0 {
		return nil, errors.New("dumpsys battery printed no level")
	}
	if b.Scale > 0 && b.Scale != 100 {
		b.Level = b.Level * 100 / b.Scale
	}
	b.PoweredBy = strings.Join(powers, "+")
	b.Charging = b.Status == "charging" || b.Status == "full" || len(powers) > 0
	return b, nil
}

// batchSizePattern reads "Physical size: 1080x2400" and "Override size: ...".
var batchSizePattern = regexp.MustCompile(`(?i)(physical|override)\s+size:\s*(\d+)\s*x\s*(\d+)`)

// parseBatchScreenSize reads `wm size`.
func parseBatchScreenSize(out []byte) (*batchScreenSize, error) {
	var s batchScreenSize
	for _, match := range batchSizePattern.FindAllStringSubmatch(string(out), -1) {
		w, _ := strconv.Atoi(match[2])
		h, _ := strconv.Atoi(match[3])
		if w <= 0 || h <= 0 {
			continue
		}
		switch strings.ToLower(match[1]) {
		case "physical":
			if s.Width == 0 {
				s.Width, s.Height = w, h
			}
		case "override":
			s.Width, s.Height, s.Overridden = w, h, true
		}
	}
	if s.Width == 0 || s.Height == 0 {
		return nil, errors.New("wm size printed no screen size")
	}
	return &s, nil
}

// runBatchCommand runs a whitelisted read-only command on one device.
func runBatchCommand(ctx context.Context, runner *swarm.Runner, job swarm.Job, command []string) (swarm.Result, error) {
	out, err := runner.Shell(ctx, job.Serial, command...)
	res := swarm.Result{
		Output: string(out),
		Detail: map[string]any{"command": strings.Join(command, " ")},
	}
	if err != nil {
		return res, err
	}
	res.Summary = batchLine(string(out))
	if res.Summary == "" {
		res.Summary = "ok"
	}
	return res, nil
}

// syncBatchFile pushes a file to every device, or pulls it with pull.
func syncBatchFile(ctx context.Context, runner *swarm.Runner, job swarm.Job, local, remote string, pull bool) (swarm.Result, error) {
	var (
		out  []byte
		err  error
		mode = "push"
	)
	if pull {
		mode = "pull"
		out, err = runner.Run(ctx, job.Serial, "pull", remote, local)
	} else {
		out, err = runner.Run(ctx, job.Serial, "push", local, remote)
	}
	res := swarm.Result{
		Output: string(out),
		Detail: map[string]any{"direction": mode, "local": local, "remote": remote},
	}
	if err != nil {
		return res, err
	}
	res.Summary = mode + " ok"
	return res, nil
}

// checkBatchSyncPaths checks a transfer before any device is touched.
func checkBatchSyncPaths(local, remote string, pull bool) error {
	if err := checkBatchRemotePath(remote); err != nil {
		return err
	}
	abs, err := filepath.Abs(local)
	if err != nil {
		return err
	}
	if pull {
		if info, err := os.Stat(abs); err == nil && info.IsDir() {
			return nil
		}
		dir := filepath.Dir(abs)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("the local directory %s does not exist", dir)
		}
		return nil
	}
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("local file: %w", err)
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return fmt.Errorf("%s is not a file or a directory", abs)
	}
	return nil
}

// checkBatchRemotePath keeps a transfer inside an absolute device path with no
// surprises. adb takes it as argv, so this is about intent, not injection.
func checkBatchRemotePath(p string) error {
	if p == "" {
		return errors.New("the device path is empty")
	}
	if !strings.HasPrefix(p, "/") {
		return fmt.Errorf("the device path must be absolute, for example /sdcard/file: %q", p)
	}
	if strings.ContainsAny(p, "\x00\n\r") {
		return errors.New("the device path contains a control character")
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return errors.New("the device path must not contain ..")
		}
	}
	return nil
}

// captureBatchScreen captures one device and writes the picture into dir.
func captureBatchScreen(ctx context.Context, client *adb.Client, job swarm.Job, dir string, width int, format string) (swarm.Result, error) {
	data, err := client.Capture(ctx, job.Serial, adb.CaptureOptions{MaxWidth: width, Format: format})
	if err != nil {
		return swarm.Result{}, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return swarm.Result{}, err
	}
	ext := "png"
	if format == "jpeg" {
		ext = "jpg"
	}
	name := fmt.Sprintf("perekat-screen-%s-%d.%s", safeBatchFilePart(job.Serial), time.Now().UnixNano(), ext)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return swarm.Result{}, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return swarm.Result{
		Summary: abs,
		Detail:  map[string]any{"path": abs, "bytes": len(data), "format": format},
	}, nil
}

// safeBatchFilePart turns a serial into a file name: emulator-5554, 192.168.1.5_5555.
func safeBatchFilePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "device"
	}
	return b.String()
}

// batchDeviceRow is one device in the devices report.
type batchDeviceRow struct {
	Serial string   `json:"serial"`
	Alias  string   `json:"alias,omitempty"`
	Tags   []string `json:"tags,omitempty"`
	State  string   `json:"state"`
	Usable bool     `json:"usable"`
	Model  string   `json:"model,omitempty"`
	USB    bool     `json:"usb"`
}

type batchDevicesReport struct {
	Operation string              `json:"operation"`
	Devices   []batchDeviceRow    `json:"devices"`
	Aliases   map[string]string   `json:"aliases"`
	Tags      map[string][]string `json:"tags"`
}

// batchDevices lists connected devices next to the names people gave them.
func batchDevices(ctx context.Context, cfg batchConfig, reg *swarm.Registry, manager *adb.Manager, args []string) error {
	fs := newBatchFlagSet(cfg, "batch devices")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	devices, err := manager.Devices(ctx)
	if err != nil {
		return err
	}
	aliases, err := reg.Aliases()
	if err != nil {
		return err
	}
	tags, err := reg.Tags()
	if err != nil {
		return err
	}
	rows := make([]batchDeviceRow, 0, len(devices)+len(aliases))
	listed := make(map[string]bool, len(devices))
	for _, d := range devices {
		listed[d.Serial] = true
		rows = append(rows, batchDeviceRow{
			Serial: d.Serial, Alias: reg.AliasFor(d.Serial), Tags: reg.TagsFor(d.Serial),
			State: d.State, Usable: d.Usable(), Model: d.Model, USB: d.USB,
		})
	}
	// An alias whose device is away is still worth showing: that is why the
	// reconnect hints exist.
	var missing []string
	seen := make(map[string]bool)
	for _, serial := range aliases {
		if !listed[serial] && !seen[serial] {
			seen[serial] = true
			missing = append(missing, serial)
		}
	}
	sort.Strings(missing)
	for _, serial := range missing {
		rows = append(rows, batchDeviceRow{
			Serial: serial, Alias: reg.AliasFor(serial), Tags: reg.TagsFor(serial),
			State: "not connected",
		})
	}

	if *asJSON {
		return writeBatchJSON(cfg.stdout(), batchDevicesReport{Operation: "devices", Devices: rows, Aliases: aliases, Tags: tags})
	}
	w := newBatchTabWriter(cfg)
	fmt.Fprintln(w, "NAME\tSERIAL\tSTATE\tMODEL\tTAGS")
	for _, row := range rows {
		name := row.Alias
		if name == "" {
			name = "-"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", name, row.Serial, row.State, row.Model, strings.Join(row.Tags, ","))
	}
	return w.Flush()
}

// batchNamesReport is the --json shape of alias and tag changes.
type batchNamesReport struct {
	Operation string              `json:"operation"`
	Aliases   map[string]string   `json:"aliases,omitempty"`
	Tags      map[string][]string `json:"tags,omitempty"`
}

// batchAlias shows, sets or removes device aliases.
func batchAlias(cfg batchConfig, reg *swarm.Registry, args []string) error {
	fs := newBatchFlagSet(cfg, "batch alias")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch fs.NArg() {
	case 0:
	case 1:
		name := fs.Arg(0)
		aliases, err := reg.Aliases()
		if err != nil {
			return err
		}
		serial, ok := lookupBatchName(aliases, name)
		if *asJSON {
			return writeBatchJSON(cfg.stdout(), batchNamesReport{Operation: "alias", Aliases: aliases})
		}
		if !ok {
			fmt.Fprintf(cfg.stdout(), "no alias %q\n", name)
			return nil
		}
		fmt.Fprintf(cfg.stdout(), "%s -> %s\n", strings.ToLower(name), serial)
		return nil
	case 2:
		name, target := fs.Arg(0), fs.Arg(1)
		var err error
		if target == "-" {
			err = reg.RemoveAlias(name)
		} else {
			err = reg.SetAlias(name, target)
		}
		if err != nil {
			return err
		}
	default:
		return errors.New("usage: perekat batch alias [--json] [name [serial|-]]")
	}
	aliases, err := reg.Aliases()
	if err != nil {
		return err
	}
	if *asJSON {
		return writeBatchJSON(cfg.stdout(), batchNamesReport{Operation: "alias", Aliases: aliases})
	}
	printBatchAliases(cfg, aliases)
	return nil
}

// batchTag shows, sets or removes device tags.
func batchTag(cfg batchConfig, reg *swarm.Registry, args []string) error {
	fs := newBatchFlagSet(cfg, "batch tag")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch fs.NArg() {
	case 0:
	case 1:
		tag := fs.Arg(0)
		tags, err := reg.Tags()
		if err != nil {
			return err
		}
		members, ok := lookupBatchName(tags, tag)
		if *asJSON {
			return writeBatchJSON(cfg.stdout(), batchNamesReport{Operation: "tag", Tags: tags})
		}
		if !ok {
			fmt.Fprintf(cfg.stdout(), "no tag %q\n", tag)
			return nil
		}
		fmt.Fprintf(cfg.stdout(), "%s: %s\n", strings.ToLower(tag), strings.Join(members, ", "))
		return nil
	default:
		tag, devices := fs.Arg(0), fs.Args()[1:]
		var err error
		if len(devices) == 1 && devices[0] == "-" {
			err = reg.RemoveTag(tag)
		} else {
			err = reg.SetTag(tag, devices)
		}
		if err != nil {
			return err
		}
	}
	tags, err := reg.Tags()
	if err != nil {
		return err
	}
	if *asJSON {
		return writeBatchJSON(cfg.stdout(), batchNamesReport{Operation: "tag", Tags: tags})
	}
	printBatchTags(cfg, tags)
	return nil
}

// lookupBatchName finds a map entry without case.
func lookupBatchName[V any](m map[string]V, name string) (V, bool) {
	for key, value := range m {
		if strings.EqualFold(key, strings.TrimSpace(name)) {
			return value, true
		}
	}
	var zero V
	return zero, false
}

func printBatchAliases(cfg batchConfig, aliases map[string]string) {
	if len(aliases) == 0 {
		fmt.Fprintln(cfg.stdout(), "no aliases")
		return
	}
	for _, name := range sortedBatchKeys(aliases) {
		fmt.Fprintf(cfg.stdout(), "%s -> %s\n", name, aliases[name])
	}
}

func printBatchTags(cfg batchConfig, tags map[string][]string) {
	if len(tags) == 0 {
		fmt.Fprintln(cfg.stdout(), "no tags")
		return
	}
	for _, tag := range sortedBatchKeys(tags) {
		fmt.Fprintf(cfg.stdout(), "%s: %s\n", tag, strings.Join(tags[tag], ", "))
	}
}
