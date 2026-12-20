package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/settings"
)

const configUsage = `usage: perekat config <command> [flags]

Read, compare and move the per-user configuration without the daemon.

Commands:
  export [--file PATH] [-o FILE] [--no-mask] [--json]
                             print the settings as JSON; secrets are masked
  import [--replace] [--drop-masked] [--file PATH] [--json] FILE
                             merge FILE into the settings; --replace drops
                             keys FILE does not have, --drop-masked writes
                             [redacted] over existing secrets
  diff [--file PATH] [--no-mask] [--json] FILE [OTHER]
                             show what differs between the settings and FILE,
                             or between two files
  validate [--settings] [--file PATH] [--json] [FILE]
                             check the JSON and the settings schema

Flags come before the file arguments.
  --file PATH               use PATH instead of <config>/modules.json
  --no-mask                 show secret values in export and diff
  --settings                validate PATH as a settings file even when it is
                             not named modules.json

Secrets are values under keys such as token, password, secret, api_key or
authorization. A masked value is "[redacted]"; importing one keeps the value
already in the settings instead of overwriting it.
`

// configEnv keeps the paths and streams a command uses, so tests never touch
// the real configuration directory.
type configEnv struct {
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
}

func configCommand(args []string) error {
	dir, err := identity.Dir()
	if err != nil {
		return err
	}
	return runConfig(configEnv{Dir: dir, Stdout: os.Stdout, Stderr: os.Stderr}, args)
}

func runConfig(env configEnv, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(env.stdout(), configUsage)
		return nil
	}
	op, rest := args[0], args[1:]
	switch op {
	case "export":
		return configExport(env, rest)
	case "import":
		return configImport(env, rest)
	case "diff":
		return configDiff(env, rest)
	case "validate":
		return configValidate(env, rest)
	}
	return fmt.Errorf("unknown config command %q (want export, import, diff or validate)", op)
}

func (env configEnv) stdout() io.Writer {
	if env.Stdout == nil {
		return io.Discard
	}
	return env.Stdout
}

func (env configEnv) stderr() io.Writer {
	if env.Stderr == nil {
		return io.Discard
	}
	return env.Stderr
}

func (env configEnv) flags(name string) (*flag.FlagSet, *string, *bool, *bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(env.stderr())
	file := fs.String("file", "", "configuration file (default: <config>/modules.json)")
	noMask := fs.Bool("no-mask", false, "show secret values")
	isSettings := fs.Bool("settings", false, "validate as a settings file")
	return fs, file, noMask, isSettings
}

func (env configEnv) path(file string) string {
	if file != "" {
		return file
	}
	return filepath.Join(env.Dir, "modules.json")
}

// loadExisting reads a file that must already exist: exporting or diffing an
// empty default would look like a real, empty configuration.
func loadExisting(path string) (settings.Config, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: no such file (run the daemon once, or pass --file)", path)
	} else if err != nil {
		return nil, err
	}
	return settings.LoadConfig(path)
}

func configExport(env configEnv, args []string) error {
	fs, file, noMask, _ := env.flags("config export")
	out := fs.String("o", "", "write to this file instead of stdout")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: perekat config export [--file PATH] [-o FILE] [--no-mask] [--json]")
	}
	path := env.path(*file)
	cfg, err := loadExisting(path)
	if err != nil {
		return err
	}
	exported := cfg
	if !*noMask {
		exported = cfg.Masked()
	}
	data, err := exported.Marshal()
	if err != nil {
		return err
	}
	if *out == "" {
		if *asJSON {
			return jsonResult(env.stdout(), "config export", exported, nil)
		}
		_, err = env.stdout().Write(data)
		return err
	}
	return exported.Save(*out)
}

func configImport(env configEnv, args []string) error {
	fs, file, _, _ := env.flags("config import")
	replace := fs.Bool("replace", false, "drop keys the imported file does not have")
	dropMasked := fs.Bool("drop-masked", false, "write [redacted] over existing secrets")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: perekat config import [--replace] [--drop-masked] [--file PATH] [--json] FILE")
	}
	source := fs.Arg(0)
	src, err := loadExisting(source)
	if err != nil {
		return err
	}
	if err := src.Validate(settings.Schema{}); err != nil {
		return fmt.Errorf("%s: refusing to import: %w", source, err)
	}
	path := env.path(*file)
	target, err := settings.LoadConfig(path)
	if err != nil {
		return err
	}
	result, report := target.Import(src, settings.ImportOptions{Replace: *replace, DropMasked: *dropMasked})
	schema := settings.Schema{}
	if filepath.Base(path) == "modules.json" {
		schema.Settings = true
	}
	if err := result.Validate(schema); err != nil {
		return fmt.Errorf("%s: refusing to import: %w", source, err)
	}
	if err := result.Save(path); err != nil {
		return err
	}
	verb := "merged"
	if *replace {
		verb = "replaced"
	}
	if *asJSON {
		return jsonResult(env.stdout(), "config import", map[string]any{
			"source": source, "path": path, "replace": *replace,
			"merged": len(report.Set), "kept": nonNil(report.Kept), "dropped": nonNil(report.Dropped),
		}, nil)
	}
	fmt.Fprintf(env.stdout(), "%s %d value(s) from %s into %s\n", verb, len(report.Set), source, path)
	if len(report.Kept) > 0 {
		fmt.Fprintf(env.stdout(), "kept %d masked value(s): %s\n", len(report.Kept), strings.Join(report.Kept, ", "))
	}
	if len(report.Dropped) > 0 {
		fmt.Fprintf(env.stdout(), "did not write %d masked value(s) with nothing to keep: %s\n", len(report.Dropped), strings.Join(report.Dropped, ", "))
	}
	return nil
}

func configDiff(env configEnv, args []string) error {
	fs, file, noMask, _ := env.flags("config diff")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return fmt.Errorf("usage: perekat config diff [--file PATH] [--no-mask] [--json] FILE [OTHER]")
	}
	leftPath := env.path(*file)
	rightPath := fs.Arg(0)
	if fs.NArg() == 2 {
		leftPath, rightPath = fs.Arg(0), fs.Arg(1)
	}
	left, err := loadExisting(leftPath)
	if err != nil {
		return err
	}
	right, err := loadExisting(rightPath)
	if err != nil {
		return err
	}
	changes := left.Diff(right)
	if !*noMask {
		changes = left.MaskedDiff(right)
	}
	if *asJSON {
		if changes == nil {
			changes = []settings.Change{}
		}
		return jsonResult(env.stdout(), "config diff", map[string]any{
			"left": leftPath, "right": rightPath, "same": len(changes) == 0, "changes": changes,
		}, nil)
	}
	if len(changes) == 0 {
		fmt.Fprintf(env.stdout(), "%s and %s are the same\n", leftPath, rightPath)
		return nil
	}
	w := env.stdout()
	for _, ch := range changes {
		switch ch.Kind {
		case "added":
			fmt.Fprintf(w, "+ %s = %s\n", ch.Path, showValue(ch.New))
		case "removed":
			fmt.Fprintf(w, "- %s = %s\n", ch.Path, showValue(ch.Old))
		default:
			fmt.Fprintf(w, "~ %s: %s -> %s\n", ch.Path, showValue(ch.Old), showValue(ch.New))
		}
	}
	return nil
}

func configValidate(env configEnv, args []string) error {
	fs, file, _, isSettings := env.flags("config validate")
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: perekat config validate [--settings] [--file PATH] [--json] [FILE]")
	}
	path := env.path(*file)
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	}
	cfg, err := loadExisting(path)
	if err != nil {
		if *asJSON {
			return jsonResult(env.stdout(), "config validate", map[string]any{"path": path, "valid": false}, err)
		}
		return err
	}
	schema := settings.Schema{Settings: *isSettings || filepath.Base(path) == "modules.json"}
	if err := cfg.Validate(schema); err != nil {
		err = fmt.Errorf("%s: %w", path, err)
		if *asJSON {
			return jsonResult(env.stdout(), "config validate", map[string]any{"path": path, "valid": false}, err)
		}
		return err
	}
	namespaces := 0
	if modules, ok := cfg["modules"].(map[string]any); ok {
		namespaces = len(modules)
	}
	if *asJSON {
		return jsonResult(env.stdout(), "config validate", map[string]any{"path": path, "valid": true, "namespaces": namespaces}, nil)
	}
	fmt.Fprintf(env.stdout(), "%s: valid (%d namespace(s))\n", path, namespaces)
	return nil
}

// nonNil turns a nil string slice into an empty one, so JSON has [] and not
// null for a list that is simply empty.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// showValue prints a JSON value on one line.
func showValue(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}
