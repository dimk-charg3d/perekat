package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/charg3d/perekat/internal/capability"
	"github.com/charg3d/perekat/internal/identity"
)

// capabilityEnv overrides where the capability token store lives, for tests
// and for a daemon started with a non-default config directory.
const capabilityEnv = "PEREKAT_CAPABILITY_TOKENS"

// tokenCommand dispatches "perekat token".
func tokenCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: perekat token <issue|list|revoke|check|prune>")
	}
	switch args[0] {
	case "issue":
		return tokenIssue(args[1:])
	case "list":
		return tokenList(args[1:])
	case "revoke":
		return tokenRevoke(args[1:])
	case "check":
		return tokenCheck(args[1:])
	case "prune":
		return tokenPrune(args[1:])
	}
	return fmt.Errorf("unknown token command %q (want issue, list, revoke, check or prune)", args[0])
}

// scopeList collects a repeatable --scope flag.
type scopeList []string

func (s *scopeList) String() string { return strings.Join(*s, ",") }

func (s *scopeList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// capabilityPath is the token file: the environment override, otherwise the
// one beside agent_policy.json in the perekat config directory.
func capabilityPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(capabilityEnv)); p != "" {
		return p, nil
	}
	dir, err := identity.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, capability.FileName), nil
}

func openCapabilityStore() (*capability.Store, error) {
	path, err := capabilityPath()
	if err != nil {
		return nil, err
	}
	return capability.Open(path)
}

// tokenIssue creates a token and shows its secret once.
func tokenIssue(args []string) error {
	fs := flag.NewFlagSet("token issue", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var scopes scopeList
	fs.Var(&scopes, "scope", "capability scope, repeatable: screen:read, input:tap, fs:read:/path, compute:exec")
	ttl := fs.String("ttl", "10m", "lifetime: a duration such as 10m or 1h, or session")
	calls := fs.Int("calls", 0, "maximum calls; 0 means unlimited")
	name := fs.String("name", "", "a name shown in the list")
	owner := fs.String("owner", "", "the agent or person the token belongs to")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: perekat token issue --scope <scope> [--ttl 10m] [--calls N] [--name NAME] [--owner WHO] [--json]")
	}
	store, err := openCapabilityStore()
	if err != nil {
		return err
	}
	issued, err := store.Issue(capability.IssueSpec{
		Name:     *name,
		Owner:    *owner,
		Scopes:   scopes,
		TTL:      *ttl,
		MaxCalls: *calls,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, issued)
	}
	tok := issued.Token
	fmt.Printf("token %s", tok.ID)
	if tok.Name != "" {
		fmt.Printf(" (%s)", tok.Name)
	}
	fmt.Println()
	fmt.Println("scopes:", tok.ScopeList())
	fmt.Println("expires:", expiryText(tok, time.Now()))
	fmt.Println("calls:", tok.CallsText())
	fmt.Println("secret:", issued.Secret)
	fmt.Println("store the secret now: it is not shown again")
	return nil
}

// tokenList shows active tokens, or every token with --all.
func tokenList(args []string) error {
	fs := flag.NewFlagSet("token list", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	all := fs.Bool("all", false, "include expired and revoked tokens")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: perekat token list [--all] [--json]")
	}
	store, err := openCapabilityStore()
	if err != nil {
		return err
	}
	list, err := store.List(*all)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, list)
	}
	if len(list) == 0 {
		fmt.Println("no active tokens")
		return nil
	}
	now := time.Now()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tOWNER\tSCOPES\tEXPIRES\tCALLS")
	for _, tok := range list {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
			tok.ID, tok.Name, tok.Owner, tok.ScopeList(), expiryText(tok, now), tok.CallsText())
	}
	return w.Flush()
}

// expiryText names the state of a token before its remaining time.
func expiryText(tok capability.Token, now time.Time) string {
	switch {
	case tok.Revoked:
		return "revoked"
	case tok.Expired(now):
		return "expired"
	case tok.ExpiresAt == nil:
		return "session"
	}
	return fmt.Sprintf("%s (%s left)", tok.ExpiresAt.Format(time.RFC3339), capability.FormatExpiry(tok.ExpiresAt, now))
}

// tokenRevoke revokes one token at once.
func tokenRevoke(args []string) error {
	fs := flag.NewFlagSet("token revoke", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: perekat token revoke <id|name> [--json]")
	}
	store, err := openCapabilityStore()
	if err != nil {
		return err
	}
	tok, err := store.Revoke(fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, tok)
	}
	fmt.Printf("revoked %s", tok.ID)
	if tok.Name != "" {
		fmt.Printf(" (%s)", tok.Name)
	}
	fmt.Println()
	return nil
}

// tokenCheck validates a secret from PEREKAT_TOKEN or stdin against one
// scope. --use spends a call; without it the check is a dry run.
func tokenCheck(args []string) error {
	fs := flag.NewFlagSet("token check", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var scopes scopeList
	fs.Var(&scopes, "scope", "the scope to check, e.g. screen:read")
	use := fs.Bool("use", false, "count this check against the call limit")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(scopes) != 1 {
		return fmt.Errorf("usage: perekat token check --scope <scope> [--use] [--json]")
	}
	scope, err := capability.ParseScope(scopes[0])
	if err != nil {
		return err
	}
	secret, err := readTokenSecret()
	if err != nil {
		return err
	}
	store, err := openCapabilityStore()
	if err != nil {
		return err
	}
	req := capability.Request{Scope: scope}
	var tok capability.Token
	if *use {
		tok, err = store.Verify(secret, req)
	} else {
		tok, err = store.Check(secret, req)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, tok)
	}
	fmt.Printf("ok: %s", tok.ID)
	if tok.Name != "" {
		fmt.Printf(" (%s)", tok.Name)
	}
	fmt.Printf(", %s, calls %s\n", tok.ScopeList(), tok.CallsText())
	return nil
}

// readTokenSecret reads the secret from PEREKAT_TOKEN, or one line from
// stdin so it never lands in shell history.
func readTokenSecret() (string, error) {
	if v := strings.TrimSpace(os.Getenv("PEREKAT_TOKEN")); v != "" {
		return v, nil
	}
	fmt.Fprintln(os.Stderr, "capability secret (or set PEREKAT_TOKEN):")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("could not read the capability secret from stdin: %w", err)
	}
	secret := strings.TrimSpace(line)
	if secret == "" {
		return "", fmt.Errorf("no capability secret was given; set PEREKAT_TOKEN or paste the secret on stdin")
	}
	return secret, nil
}

// tokenPrune drops revoked and expired tokens.
func tokenPrune(args []string) error {
	fs := flag.NewFlagSet("token prune", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: perekat token prune [--json]")
	}
	store, err := openCapabilityStore()
	if err != nil {
		return err
	}
	removed, err := store.Prune()
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, map[string]int{"removed": removed})
	}
	fmt.Printf("removed %d token(s)\n", removed)
	return nil
}
