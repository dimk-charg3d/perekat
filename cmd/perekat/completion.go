package main

import (
	"fmt"
	"strings"
)

// cliCommand is one entry of the command tree that completion and the usage
// text describe. Sub are the words accepted after it; Flags are the long
// options it takes.
type cliCommand struct {
	Name  string
	Desc  string
	Sub   []string
	Flags []string
}

// cliCommands is the top-level tree. It mirrors the switch in main.go; a test
// checks that every name here is dispatched and every dispatched name is here.
var cliCommands = []cliCommand{
	{Name: "version", Desc: "show the version", Flags: []string{"--json"}},
	{Name: "daemon", Desc: "run in the foreground and keep links to devices", Flags: []string{"-v", "-web"}},
	{Name: "devices", Desc: "list connected and paired devices", Flags: []string{"--json"}},
	{Name: "doctor", Desc: "check the daemon, socket, network, relay and peers", Flags: []string{"--json", "--fix", "--check", "--list"}},
	{Name: "refresh", Desc: "look for devices again", Flags: []string{"--json"}},
	{Name: "pair", Desc: "ask a device to pair, or accept its request", Flags: []string{"--json"}},
	{Name: "unpair", Desc: "forget a device, or refuse its request", Flags: []string{"--json"}},
	{Name: "remote", Desc: "toggle remote control of a device", Flags: []string{"--json"}},
	{Name: "send", Desc: "send files to a device", Flags: []string{"--json"}},
	{Name: "run", Desc: "run a command the device offers, or list them", Flags: []string{"--json"}},
	{Name: "commands", Desc: "show the file that defines offered commands", Flags: []string{"--json"}},
	{Name: "relay", Desc: "remote access through a relay server", Sub: []string{"setup", "join", "leave"}, Flags: []string{"--json"}},
	{Name: "ping", Desc: "show a notification on a device", Flags: []string{"--json"}},
	{Name: "ring", Desc: "make a device play a sound", Flags: []string{"--json"}},
	{Name: "screen", Desc: "take a screenshot", Flags: []string{"--json", "-o", "--width", "--format"}},
	{Name: "gesture", Desc: "touch a device's screen or read its tree", Sub: []string{"tap", "swipe", "back", "text", "ui_tree"}, Flags: []string{"--json"}},
	{Name: "batch", Desc: "do one thing on every selected adb device", Sub: []string{"devices", "status", "run", "sync", "screen", "alias", "tag"}, Flags: []string{"--json", "-d", "-t", "--all", "--limit", "--timeout"}},
	{Name: "macro", Desc: "record and replay multi-step scenarios", Sub: []string{"list", "record", "run", "export", "import"}, Flags: []string{"--json", "--dir", "--device", "--repeat"}},
	{Name: "token", Desc: "capability tokens for agents", Sub: []string{"issue", "list", "revoke", "check", "prune"}, Flags: []string{"--json", "--scope", "--ttl", "--calls", "--all"}},
	{Name: "audit", Desc: "read the agent audit journal", Sub: []string{"tail", "search", "export", "verify"}, Flags: []string{"--json", "--file", "--agent", "--device", "--action", "--decision", "--since", "--until", "--text", "--limit", "--format", "-o"}},
	{Name: "config", Desc: "read, compare and move the configuration", Sub: []string{"export", "import", "diff", "validate"}, Flags: []string{"--file", "--no-mask", "--settings", "--replace", "--drop-masked", "-o"}},
	{Name: "profile", Desc: "named presets of the agent configuration", Sub: []string{"list", "show", "apply"}, Flags: []string{"--json", "--dry-run", "--home", "--cwd", "--dir"}},
	{Name: "completion", Desc: "print a shell completion script", Sub: []string{"bash", "zsh", "fish"}},
	{Name: "mcp", Desc: "serve the device network as MCP tools", Sub: []string{"doctor", "config", "install", "test"}, Flags: []string{"--http", "--dry-run", "--json", "--client", "--timeout"}},
	{Name: "ask", Desc: "ask a local model a question", Flags: []string{"--json", "-device", "-model", "-endpoint", "-allow-lan", "-timeout"}},
	{Name: "llm", Desc: "work with a local model server", Sub: []string{"doctor"}, Flags: []string{"--json", "-model", "-endpoint", "-allow-lan"}},
	{Name: "agent", Desc: "show or change what agents may do", Sub: []string{"policy"}, Flags: []string{"--json"}},
	{Name: "phone", Desc: "run the daemon inside the Android app"},
}

// completionCommand prints the completion script of one shell.
func completionCommand(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: perekat completion <bash|zsh|fish>")
	}
	script, err := completionScript(args[0])
	if err != nil {
		return err
	}
	fmt.Print(script)
	return nil
}

// completionScript builds the script for a shell.
func completionScript(shell string) (string, error) {
	switch shell {
	case "bash":
		return bashCompletion(), nil
	case "zsh":
		return zshCompletion(), nil
	case "fish":
		return fishCompletion(), nil
	}
	return "", fmt.Errorf("unknown shell %q (want bash, zsh or fish)", shell)
}

// topLevelWords is the space-separated command list.
func topLevelWords() string {
	names := make([]string, len(cliCommands))
	for i, c := range cliCommands {
		names[i] = c.Name
	}
	return strings.Join(names, " ")
}

// wordsFor is the completion list after a subcommand: its subcommands, then
// its flags.
func wordsFor(c cliCommand) string {
	words := append(append([]string{}, c.Sub...), c.Flags...)
	return strings.Join(words, " ")
}

func bashCompletion() string {
	var b strings.Builder
	b.WriteString(`# bash completion for perekat
# Install: perekat completion bash > ~/.local/share/bash-completion/completions/perekat
_perekat() {
  local cur cmd
  cur="${COMP_WORDS[COMP_CWORD]}"
  if [ "$COMP_CWORD" -eq 1 ]; then
    COMPREPLY=( $(compgen -W "` + topLevelWords() + `" -- "$cur") )
    return
  fi
  cmd="${COMP_WORDS[1]}"
  case "$cmd" in
`)
	for _, c := range cliCommands {
		if len(c.Sub) == 0 && len(c.Flags) == 0 {
			continue
		}
		fmt.Fprintf(&b, "    %s) COMPREPLY=( $(compgen -W \"%s\" -- \"$cur\") );;\n", c.Name, wordsFor(c))
	}
	b.WriteString(`  esac
}
complete -F _perekat perekat
`)
	return b.String()
}

func zshCompletion() string {
	var b strings.Builder
	b.WriteString(`#compdef perekat
# Install: perekat completion zsh > "${fpath[1]}/_perekat"
_perekat() {
  local -a commands
  commands=(
`)
	for _, c := range cliCommands {
		fmt.Fprintf(&b, "    '%s:%s'\n", c.Name, strings.ReplaceAll(c.Desc, "'", ""))
	}
	b.WriteString(`  )
  if (( CURRENT == 2 )); then
    _describe 'command' commands
    return
  fi
  case $words[2] in
`)
	for _, c := range cliCommands {
		if len(c.Sub) == 0 && len(c.Flags) == 0 {
			continue
		}
		fmt.Fprintf(&b, "    %s) _values 'option' %s;;\n", c.Name, wordsFor(c))
	}
	b.WriteString(`  esac
}
_perekat "$@"
`)
	return b.String()
}

func fishCompletion() string {
	var b strings.Builder
	b.WriteString("# fish completion for perekat\n")
	b.WriteString("# Install: perekat completion fish > ~/.config/fish/completions/perekat.fish\n")
	b.WriteString("complete -c perekat -f\n")
	for _, c := range cliCommands {
		fmt.Fprintf(&b, "complete -c perekat -n '__fish_use_subcommand' -a %s -d '%s'\n", c.Name, strings.ReplaceAll(c.Desc, "'", ""))
	}
	for _, c := range cliCommands {
		if len(c.Sub) == 0 {
			continue
		}
		fmt.Fprintf(&b, "complete -c perekat -n '__fish_seen_subcommand_from %s' -a '%s'\n", c.Name, strings.Join(c.Sub, " "))
	}
	return b.String()
}
