package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/deploy"
	"github.com/charg3d/perekat/internal/ipc"
	"github.com/charg3d/perekat/internal/version"
)

// This file adds --json to the commands that print for a person. The plain
// path is the old function, untouched; the JSON path gathers the same facts
// into one envelope.

func versionCommand(args []string) error {
	return runPlain(args, "version",
		func(a []string) error {
			if len(a) != 0 {
				return fmt.Errorf("usage: perekat version")
			}
			fmt.Println("perekat", version.Version)
			return nil
		},
		func(a []string) (any, error) {
			if len(a) != 0 {
				return nil, fmt.Errorf("usage: perekat version")
			}
			return map[string]string{"name": "perekat", "version": version.Version}, nil
		})
}

func devicesCommand(args []string) error {
	return runPlain(args, "devices",
		func(a []string) error {
			if len(a) != 0 {
				return fmt.Errorf("usage: perekat devices")
			}
			return devices()
		},
		func(a []string) (any, error) {
			if len(a) != 0 {
				return nil, fmt.Errorf("usage: perekat devices")
			}
			client, err := ipc.NewClient()
			if err != nil {
				return nil, err
			}
			list, err := client.Devices()
			if list == nil {
				list = []core.DeviceInfo{}
			}
			return list, err
		})
}

func refreshCommand(args []string) error {
	return runPlain(args, "refresh",
		func(a []string) error {
			if len(a) != 0 {
				return fmt.Errorf("usage: perekat refresh")
			}
			return withClient(func(c *ipc.Client) error { return c.Refresh() })
		},
		func(a []string) (any, error) {
			if len(a) != 0 {
				return nil, fmt.Errorf("usage: perekat refresh")
			}
			err := withClient(func(c *ipc.Client) error { return c.Refresh() })
			return map[string]bool{"refreshed": err == nil}, err
		})
}

func pairCommand(args []string) error {
	usage := func() error {
		return fmt.Errorf("usage: perekat pair <device> [key]")
	}
	return runPlain(args, "pair",
		func(a []string) error {
			if len(a) != 1 && len(a) != 2 {
				return usage()
			}
			key := ""
			if len(a) == 2 {
				key = a[1]
			}
			return pair(a[0], key)
		},
		func(a []string) (any, error) {
			if len(a) != 1 && len(a) != 2 {
				return nil, usage()
			}
			key := ""
			if len(a) == 2 {
				key = a[1]
			}
			client, err := ipc.NewClient()
			if err != nil {
				return nil, err
			}
			d, err := client.Pair(a[0], key)
			if err != nil {
				return nil, err
			}
			return map[string]any{"device": d.Name, "paired": d.Paired, "key": d.Key}, nil
		})
}

func unpairCommand(args []string) error {
	return runPlain(args, "unpair",
		func(a []string) error {
			if len(a) != 1 {
				return fmt.Errorf("usage: perekat unpair <device>")
			}
			return unpair(a[0])
		},
		func(a []string) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("usage: perekat unpair <device>")
			}
			if err := unpair(a[0]); err != nil {
				return nil, err
			}
			return map[string]any{"device": a[0], "unpaired": true}, nil
		})
}

func remoteCommand(args []string) error {
	return runPlain(args, "remote",
		func(a []string) error {
			if len(a) != 1 {
				return fmt.Errorf("usage: perekat remote <device|off>")
			}
			return remote(a[0])
		},
		func(a []string) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("usage: perekat remote <device|off>")
			}
			client, err := ipc.NewClient()
			if err != nil {
				return nil, err
			}
			if a[0] == "off" {
				if err := client.RemoteOff(); err != nil {
					return nil, err
				}
				return map[string]any{"active": false}, nil
			}
			active, err := client.Remote(a[0])
			return map[string]any{"device": a[0], "active": active}, err
		})
}

func pingCommand(args []string) error {
	return deviceSignalCommand(args, "ping", func(c *ipc.Client, device string) error { return c.Ping(device) })
}

func ringCommand(args []string) error {
	return deviceSignalCommand(args, "ring", func(c *ipc.Client, device string) error { return c.Ring(device) })
}

// deviceSignalCommand is the shared shape of ping and ring: one device, one
// call, no answer.
func deviceSignalCommand(args []string, name string, do func(*ipc.Client, string) error) error {
	return runPlain(args, name,
		func(a []string) error {
			if len(a) != 1 {
				return fmt.Errorf("usage: perekat %s <device>", name)
			}
			return withClient(func(c *ipc.Client) error { return do(c, a[0]) })
		},
		func(a []string) (any, error) {
			if len(a) != 1 {
				return nil, fmt.Errorf("usage: perekat %s <device>", name)
			}
			err := withClient(func(c *ipc.Client) error { return do(c, a[0]) })
			return map[string]any{"device": a[0], "ok": err == nil}, err
		})
}

func commandsCommand(args []string) error {
	return runPlain(args, "commands",
		func(a []string) error {
			if len(a) != 0 {
				return fmt.Errorf("usage: perekat commands")
			}
			return commands()
		},
		func(a []string) (any, error) {
			if len(a) != 0 {
				return nil, fmt.Errorf("usage: perekat commands")
			}
			var path string
			err := withClient(func(c *ipc.Client) error {
				var err error
				path, err = c.CommandsPath()
				return err
			})
			return map[string]any{"path": path}, err
		})
}

func sendCommand(args []string) error {
	usage := func() error { return fmt.Errorf("usage: perekat send <device> <file>...") }
	return runPlain(args, "send",
		func(a []string) error {
			if len(a) < 2 {
				return usage()
			}
			return send(a[0], a[1:])
		},
		func(a []string) (any, error) {
			if len(a) < 2 {
				return nil, usage()
			}
			device, files := a[0], a[1:]
			for i, f := range files {
				abs, err := filepath.Abs(f)
				if err != nil {
					return nil, err
				}
				files[i] = abs
			}
			if err := withClient(func(c *ipc.Client) error { return c.Send(device, files) }); err != nil {
				return nil, err
			}
			return map[string]any{"device": device, "files": files, "sent": len(files)}, nil
		})
}

func runCommand(args []string) error {
	usage := func() error { return fmt.Errorf("usage: perekat run <device> [command]") }
	return runPlain(args, "run",
		func(a []string) error {
			if len(a) != 1 && len(a) != 2 {
				return usage()
			}
			return run(a[0], a[1:])
		},
		func(a []string) (any, error) {
			if len(a) != 1 && len(a) != 2 {
				return nil, usage()
			}
			if len(a) == 2 {
				err := withClient(func(c *ipc.Client) error { return c.Run(a[0], a[1]) })
				return map[string]any{"device": a[0], "command": a[1], "ran": err == nil}, err
			}
			client, err := ipc.NewClient()
			if err != nil {
				return nil, err
			}
			list, err := client.Devices()
			if err != nil {
				return nil, err
			}
			for _, d := range list {
				if d.ID == a[0] || strings.EqualFold(d.Name, a[0]) {
					cmds := d.Commands
					if cmds == nil {
						cmds = []core.Command{}
					}
					return map[string]any{"device": d.Name, "commands": cmds}, nil
				}
			}
			return nil, fmt.Errorf("no device named %q; run `perekat devices` to see the names", a[0])
		})
}

func relayJSONCommand(args []string) error {
	return runPlain(args, "relay", relayCommand, collectRelay)
}

// collectRelay mirrors relayCommand and returns what it did.
func collectRelay(args []string) (any, error) {
	client, err := ipc.NewClient()
	if err != nil {
		return nil, err
	}
	switch {
	case len(args) == 0:
		return client.RelayStatus()
	case args[0] == "setup" && len(args) == 2:
		target, err := deploy.ParseTarget(args[1])
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(os.Stderr, "Password for %s@%s (leave empty to use your SSH key): ", target.User, target.Host)
		password, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return nil, err
		}
		target.Password = string(password)
		if err := client.RelaySetup(target); err != nil {
			return nil, err
		}
		return client.RelayStatus()
	case args[0] == "join" && len(args) == 2:
		if err := client.RelayJoin(args[1]); err != nil {
			return nil, err
		}
		return map[string]any{"joined": true}, nil
	case args[0] == "leave" && len(args) == 1:
		if err := client.RelayLeave(); err != nil {
			return nil, err
		}
		return map[string]any{"left": true}, nil
	}
	return nil, fmt.Errorf("usage: perekat relay [|setup [user@]host[:port]|join <code>|leave]")
}

func screenJSONCommand(args []string) error {
	rest, asJSON := splitJSONFlag(args)
	if !asJSON {
		return screenCommand(rest)
	}
	opts, err := parseScreenArgs(rest)
	if err != nil {
		return emitJSON("screen", nil, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	client, err := ipc.NewClient()
	if err != nil {
		return emitJSON("screen", nil, err)
	}
	data, err := client.ScreenFormat(ctx, opts.Device, opts.Width, opts.Format, 16<<20)
	if err != nil {
		return emitJSON("screen", nil, err)
	}
	path := opts.Output
	if path == "" {
		path = fmt.Sprintf("perekat-screen-%d.%s", time.Now().UnixNano(), pictureExt(data, opts.Format))
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return emitJSON("screen", nil, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return emitJSON("screen", nil, err)
	}
	return emitJSON("screen", map[string]any{"device": opts.Device, "path": abs, "format": opts.Format, "bytes": len(data)}, nil)
}

func gestureJSONCommand(args []string) error {
	rest, asJSON := splitJSONFlag(args)
	if !asJSON {
		return gestureCommand(rest)
	}
	op, err := parseGestureArgs(rest)
	if err != nil {
		return emitJSON("gesture", nil, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), deviceTimeout)
	defer cancel()
	client, err := ipc.NewClient()
	if err != nil {
		return emitJSON("gesture", nil, err)
	}
	if op.UITree {
		ans, err := client.UITree(ctx, op.Device)
		return emitJSON("gesture", ans, err)
	}
	err = client.Gesture(ctx, op.Gesture)
	return emitJSON("gesture", map[string]any{"device": op.Device, "op": op.Gesture.Op, "ok": err == nil}, err)
}
