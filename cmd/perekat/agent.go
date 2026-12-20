package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/ipc"
)

// agentCommand dispatches "perekat agent".
func agentCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: perekat agent policy [read-only|workspace|interactive]")
	}
	switch args[0] {
	case "policy":
		return agentPolicy(args[1:])
	}
	return fmt.Errorf("unknown agent command %q (want policy)", args[0])
}

// agentPolicy prints the daemon's access policy, or changes its profile.
// Changing only the profile keeps the allowed roots and recipes.
func agentPolicy(args []string) error {
	fs := flag.NewFlagSet("agent policy", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "print one JSON document")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: perekat agent policy [--json] [read-only|workspace|interactive]")
	}
	var profile agentpolicy.Profile
	if fs.NArg() == 1 {
		p, err := agentpolicy.ParseProfile(fs.Arg(0))
		if err != nil {
			return err
		}
		profile = p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := ipc.NewClient()
	if err != nil {
		if *asJSON {
			return emitJSON("agent policy", nil, err)
		}
		return err
	}
	if profile == "" {
		p, err := client.AgentPolicy(ctx)
		if err != nil {
			if *asJSON {
				return emitJSON("agent policy", nil, err)
			}
			return err
		}
		if *asJSON {
			return emitJSON("agent policy", p, nil)
		}
		printPolicy(p)
		return nil
	}
	p, err := client.SaveAgentPolicy(ctx, ipc.AgentPolicy{Policy: string(profile)})
	if err != nil {
		if *asJSON {
			return emitJSON("agent policy", nil, err)
		}
		return err
	}
	if *asJSON {
		return emitJSON("agent policy", p, nil)
	}
	printPolicy(p)
	return nil
}

// printPolicy shows an access policy in the same shape the agent routes use.
func printPolicy(p ipc.AgentPolicy) {
	fmt.Printf("access policy: %s\n", p.Profile)
	if len(p.Roots) > 0 {
		fmt.Printf("roots: %s\n", strings.Join(p.Roots, ", "))
	}
	if len(p.Recipes) > 0 {
		fmt.Printf("recipes: %s\n", strings.Join(p.Recipes, ", "))
	}
}
