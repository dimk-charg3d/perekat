package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/settings"
)

const profileUsage = `usage: perekat profile <command>

Named presets of the per-user configuration. Applying one sets only the keys
it names; other settings, namespaces and files are kept.

Commands:
  list                       show the profiles
  show [--json] NAME         show what a profile would set
  apply [--dry-run] [--json] [--home DIR] [--cwd DIR] NAME
                             merge a profile into the configuration

Profiles:
  read-only      an agent may look and read, but change nothing
  interactive    an agent asks a person before every change
  trusted-home   an agent may change files inside the home folder
  ci-headless    an agent works in the current folder with nobody to ask

apply writes agent_policy.json and the agent namespace of modules.json:
agent.profile, agent.roots and agent.allowedTools. ${HOME} and ${CWD} in a
profile are expanded when it is applied.
`

// profileEnv keeps the configuration directory and output a command uses.
type profileEnv struct {
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
}

func profileCommand(args []string) error {
	dir, err := identity.Dir()
	if err != nil {
		return err
	}
	return runProfile(profileEnv{Dir: dir, Stdout: os.Stdout, Stderr: os.Stderr}, args)
}

func runProfile(env profileEnv, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(env.stdout(), profileUsage)
		return nil
	}
	op, rest := args[0], args[1:]
	switch op {
	case "list":
		return profileList(env, rest)
	case "show":
		return profileShow(env, rest)
	case "apply":
		return profileApply(env, rest)
	}
	return fmt.Errorf("unknown profile command %q (want list, show or apply)", op)
}

func (env profileEnv) stdout() io.Writer {
	if env.Stdout == nil {
		return io.Discard
	}
	return env.Stdout
}

func (env profileEnv) stderr() io.Writer {
	if env.Stderr == nil {
		return io.Discard
	}
	return env.Stderr
}

func profileList(env profileEnv, args []string) error {
	fs := flag.NewFlagSet("profile list", flag.ContinueOnError)
	fs.SetOutput(env.stderr())
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: perekat profile list [--json]")
	}
	list := settings.Profiles()
	if *asJSON {
		return jsonResult(env.stdout(), "profile list", list, nil)
	}
	for _, p := range list {
		fmt.Fprintf(env.stdout(), "%-12s %s\n", p.Name, p.Description)
	}
	return nil
}

func profileShow(env profileEnv, args []string) error {
	fs := flag.NewFlagSet("profile show", flag.ContinueOnError)
	fs.SetOutput(env.stderr())
	asJSON := fs.Bool("json", false, "print one JSON object")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: perekat profile show [--json] NAME")
	}
	name := fs.Arg(0)
	if err := settings.ValidateProfileName(name); err != nil {
		return err
	}
	p, ok := settings.LookupProfile(name)
	if !ok {
		return fmt.Errorf("unknown profile %q (see `perekat profile list`)", name)
	}
	if *asJSON {
		return writeJSON(env.stdout(), p)
	}
	w := env.stdout()
	fmt.Fprintf(w, "profile: %s\n%s\n", p.Name, p.Description)
	for _, file := range p.Files {
		fmt.Fprintf(w, "\n%s\n", file.Name)
		data, err := file.Values.Masked().Marshal()
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func profileApply(env profileEnv, args []string) error {
	fs := flag.NewFlagSet("profile apply", flag.ContinueOnError)
	fs.SetOutput(env.stderr())
	dir := fs.String("dir", "", "configuration directory (default: the per-user one)")
	home := fs.String("home", "", "replace ${HOME}")
	cwd := fs.String("cwd", "", "replace ${CWD}")
	dryRun := fs.Bool("dry-run", false, "show what would change without writing")
	asJSON := fs.Bool("json", false, "print one JSON report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: perekat profile apply [--dry-run] [--json] [--home DIR] [--cwd DIR] NAME")
	}
	target := env.Dir
	if *dir != "" {
		target = *dir
	}
	report, err := settings.ApplyProfile(fs.Arg(0), settings.ApplyOptions{
		Dir: target, Home: *home, CWD: *cwd, DryRun: *dryRun,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(env.stdout(), report)
	}
	w := env.stdout()
	fmt.Fprintf(w, "profile %s\n", report.Profile)
	for _, f := range report.Files {
		state := "unchanged"
		switch {
		case f.Written:
			state = "written"
		case f.Changed:
			state = "would change"
		}
		fmt.Fprintf(w, "  %-18s %-12s %s\n", f.Name, state, filepath.Base(f.Path))
		if len(f.Set) > 0 {
			fmt.Fprintf(w, "    set: %v\n", f.Set)
		}
		if len(f.Kept) > 0 {
			fmt.Fprintf(w, "    kept: %v\n", f.Kept)
		}
	}
	return nil
}

// writeJSON prints one indented JSON value.
func writeJSON(w io.Writer, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}
