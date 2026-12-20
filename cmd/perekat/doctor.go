package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	// The package is aliased because this command has a doctor function of
	// its own (the daemon-oriented check in main.go).
	doctorcheck "github.com/charg3d/perekat/internal/doctor"
)

// doctorEnv builds the environment of a run. It is a variable so a test can
// substitute a fake machine.
var doctorEnv = doctorcheck.DefaultEnv

// doctorCommand runs the environment checks. Without flags it keeps the
// original daemon-oriented output; --json, --fix, --check or --list switch to
// the full report.
func doctorCommand(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fix := fs.Bool("fix", false, "repair the safe problems; dangerous ones are only reported")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	only := fs.String("check", "", "run only these checks, comma separated")
	list := fs.Bool("list", false, "list the check ids")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: perekat doctor [--json] [--fix] [--check id,...] [--list]")
	}
	if *list {
		ids := doctorcheck.IDs()
		if *asJSON {
			return jsonResult(os.Stdout, "doctor list", ids, nil)
		}
		for _, id := range ids {
			fmt.Println(id)
		}
		return nil
	}
	if !*fix && !*asJSON && *only == "" {
		return doctor()
	}

	opts := doctorcheck.Options{Fix: *fix}
	if *only != "" {
		known := map[string]bool{}
		for _, id := range doctorcheck.IDs() {
			known[id] = true
		}
		for _, part := range strings.Split(*only, ",") {
			id := strings.TrimSpace(part)
			if id == "" {
				continue
			}
			if !known[id] {
				return fmt.Errorf("unknown check %q (see `perekat doctor --list`)", id)
			}
			opts.Check = append(opts.Check, id)
		}
	}

	report := doctorcheck.Run(context.Background(), doctorEnv(), opts)
	if *asJSON {
		return doctorcheck.WriteJSON(os.Stdout, report)
	}
	doctorcheck.WriteText(os.Stdout, report)
	return nil
}
