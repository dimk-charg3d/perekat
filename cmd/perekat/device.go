package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/ipc"
)

// deviceTimeout bounds one screen or gesture call.
const deviceTimeout = 30 * time.Second

// screenOptions is the parsed form of "perekat screen".
type screenOptions struct {
	Device string
	Output string
	Width  int
	Format string
}

// parseScreenArgs reads "perekat screen <device> [-o path] [-width N]
// [-format png|jpeg]". The device comes first; the flags follow it.
func parseScreenArgs(args []string) (screenOptions, error) {
	const usage = "usage: perekat screen <device> [-o path] [--width 1200] [--format png|jpeg]"
	if len(args) == 0 {
		return screenOptions{}, fmt.Errorf("%s", usage)
	}
	opts := screenOptions{Device: args[0], Format: "png"}
	fs := flag.NewFlagSet("screen", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&opts.Output, "o", "", "where to save the picture; empty picks a name and prints it")
	fs.IntVar(&opts.Width, "width", 0, "the widest picture in pixels; 0 is the daemon's default")
	fs.StringVar(&opts.Format, "format", "png", "png or jpeg")
	if err := fs.Parse(args[1:]); err != nil {
		return screenOptions{}, err
	}
	if fs.NArg() != 0 {
		return screenOptions{}, fmt.Errorf("unexpected argument %q\n%s", fs.Arg(0), usage)
	}
	if opts.Width < 0 {
		return screenOptions{}, fmt.Errorf("--width must be 0 or more (0 keeps the daemon's default size)")
	}
	switch strings.ToLower(opts.Format) {
	case "png":
		opts.Format = "png"
	case "jpeg", "jpg":
		opts.Format = "jpeg"
	default:
		return screenOptions{}, fmt.Errorf("unknown format %q (want png or jpeg)", opts.Format)
	}
	return opts, nil
}

// screenCommand captures a device's screen, saves it and prints the path.
func screenCommand(args []string) error {
	opts, err := parseScreenArgs(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	data, err := client.ScreenFormat(ctx, opts.Device, opts.Width, opts.Format, 16<<20)
	if err != nil {
		return err
	}
	path := opts.Output
	if path == "" {
		path = fmt.Sprintf("perekat-screen-%d.%s", time.Now().UnixNano(), pictureExt(data, opts.Format))
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	fmt.Println(abs)
	return nil
}

// pictureExt names the picture by its bytes, not by what was asked for: this
// device's own screen is always PNG.
func pictureExt(data []byte, want string) string {
	if len(data) >= 8 && string(data[1:4]) == "PNG" {
		return "png"
	}
	if len(data) >= 2 && data[0] == 0xff && data[1] == 0xd8 {
		return "jpg"
	}
	if want == "jpeg" {
		return "jpg"
	}
	return "png"
}

// gestureOp is the parsed form of "perekat gesture".
type gestureOp struct {
	Device  string
	UITree  bool
	Gesture ipc.DeviceGesture
}

// parseGestureArgs reads "perekat gesture <device> <tap x y | swipe x1 y1 x2
// y2 [ms] | back | text \"...\" | ui_tree>".
func parseGestureArgs(args []string) (gestureOp, error) {
	const usage = `usage: perekat gesture <device> <tap x y | swipe x1 y1 x2 y2 [ms] | back | text "..." | ui_tree>`
	if len(args) < 2 {
		return gestureOp{}, fmt.Errorf("%s", usage)
	}
	op := gestureOp{Device: args[0], Gesture: ipc.DeviceGesture{Device: args[0]}}
	rest := args[1:]
	coord := func(name, value string) (int, error) {
		n, err := strconv.Atoi(value)
		if err != nil {
			return 0, fmt.Errorf("%s %q is not a number", name, value)
		}
		return n, nil
	}
	switch rest[0] {
	case "tap":
		if len(rest) != 3 {
			return gestureOp{}, fmt.Errorf("usage: perekat gesture <device> tap x y")
		}
		x, err := coord("tap x", rest[1])
		if err != nil {
			return gestureOp{}, err
		}
		y, err := coord("tap y", rest[2])
		if err != nil {
			return gestureOp{}, err
		}
		op.Gesture.Op, op.Gesture.X, op.Gesture.Y = "tap", x, y
	case "swipe":
		if len(rest) != 5 && len(rest) != 6 {
			return gestureOp{}, fmt.Errorf("usage: perekat gesture <device> swipe x1 y1 x2 y2 [ms]")
		}
		nums := make([]int, 4)
		for i, name := range []string{"x1", "y1", "x2", "y2"} {
			n, err := coord("swipe "+name, rest[i+1])
			if err != nil {
				return gestureOp{}, err
			}
			nums[i] = n
		}
		ms := 300
		if len(rest) == 6 {
			n, err := coord("swipe ms", rest[5])
			if err != nil {
				return gestureOp{}, err
			}
			if n < 0 {
				return gestureOp{}, fmt.Errorf("swipe duration must not be negative")
			}
			ms = n
		}
		op.Gesture.Op = "swipe"
		op.Gesture.X, op.Gesture.Y, op.Gesture.X2, op.Gesture.Y2 = nums[0], nums[1], nums[2], nums[3]
		op.Gesture.DurationMs = ms
	case "back":
		if len(rest) != 1 {
			return gestureOp{}, fmt.Errorf("usage: perekat gesture <device> back")
		}
		op.Gesture.Op = "back"
	case "text":
		text := strings.Join(rest[1:], " ")
		if strings.TrimSpace(text) == "" {
			return gestureOp{}, fmt.Errorf(`usage: perekat gesture <device> text "..."`)
		}
		op.Gesture.Op, op.Gesture.Text = "text", text
	case "ui_tree":
		if len(rest) != 1 {
			return gestureOp{}, fmt.Errorf("usage: perekat gesture <device> ui_tree")
		}
		op.UITree = true
	default:
		return gestureOp{}, fmt.Errorf("unknown gesture %q (want tap, swipe, back, text or ui_tree)", rest[0])
	}
	return op, nil
}

// gestureCommand carries out one gesture, or prints the accessibility tree.
func gestureCommand(args []string) error {
	op, err := parseGestureArgs(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	client, err := ipc.NewClient()
	if err != nil {
		return err
	}
	if op.UITree {
		ans, err := client.UITree(ctx, op.Device)
		if err != nil {
			return err
		}
		printUITree(ans)
		return nil
	}
	return client.Gesture(ctx, op.Gesture)
}

// printUITree shows the tree as it is: indented JSON for a Perekat peer, the
// XML text for an adb device (whose tree is a JSON string of the XML).
func printUITree(ans ipc.UITreeAnswer) {
	if ans.Format == "json" {
		var buf bytes.Buffer
		if json.Indent(&buf, ans.Tree, "", "  ") == nil {
			fmt.Println(buf.String())
			return
		}
	}
	var text string
	if json.Unmarshal(ans.Tree, &text) == nil {
		fmt.Println(text)
		return
	}
	fmt.Println(string(ans.Tree))
}
