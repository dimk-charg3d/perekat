// Package agentpolicy decides what an AI agent may do through Perekat.
//
// It holds the access profile, the approval broker that asks a person before
// a sensitive action, the short-lived grants of "allow for 15 minutes" and an
// append-only audit log. Path checks are its own: they resolve symlinks and
// never rely on the daemon's file sandbox.
package agentpolicy

import (
	"fmt"
)

// Profile is the access level of an agent session.
type Profile string

const (
	// ProfileReadOnly lets an agent look at devices and read allowed roots.
	ProfileReadOnly Profile = "read-only"
	// ProfileWorkspace also lets it write inside the allowed roots, use the
	// clipboard, send notifications and submit allowlisted compute recipes.
	ProfileWorkspace Profile = "workspace"
	// ProfileInteractive asks a person before every change, command,
	// screenshot or clipboard write.
	ProfileInteractive Profile = "interactive"
)

// Profiles lists every profile, in increasing order of trust.
func Profiles() []Profile {
	return []Profile{ProfileReadOnly, ProfileWorkspace, ProfileInteractive}
}

// Policy is the broker's access configuration.
type Policy struct {
	Profile      Profile  `json:"profile"`
	Roots        []string `json:"roots"`
	AllowedTools []string `json:"allowedTools,omitempty"`
}

// ParseProfile reads a profile name.
func ParseProfile(s string) (Profile, error) {
	switch p := Profile(s); p {
	case ProfileReadOnly, ProfileWorkspace, ProfileInteractive:
		return p, nil
	}
	return "", fmt.Errorf("unknown access profile %q (want read-only, workspace or interactive)", s)
}

// Action is what an agent wants to do.
type Action string

const (
	ActionRead    Action = "read"
	ActionWrite   Action = "write"
	ActionExecute Action = "execute"
)

// Decision is the broker's answer.
type Decision string

const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

// Request is one action an agent asks to perform.
type Request struct {
	DeviceID string `json:"device,omitempty"`
	Tool     string `json:"tool"`
	Action   Action `json:"action"`
	Path     string `json:"path,omitempty"`
	// Client names the agent that asked (an MCP clientInfo tag), so the audit
	// log can tell several agents sharing one endpoint apart. It is not a
	// permission and never widens a decision.
	Client string `json:"client,omitempty"`
	// Summary is a short, human-readable description shown in the approval
	// card. It must not contain secrets.
	Summary string `json:"summary,omitempty"`
	// Frame links the action to the screen frame it was drawn on, when the
	// request came from a device screen. It is recorded in the audit journal.
	Frame string `json:"frame,omitempty"`
}

// Choice is a person's answer to an approval request.
type Choice string

const (
	AllowOnce Choice = "allow_once"
	Allow15m  Choice = "allow_15m"
	DenyOnce  Choice = "deny"
)

// ParseChoice reads an approval answer.
func ParseChoice(s string) (Choice, error) {
	switch c := Choice(s); c {
	case AllowOnce, Allow15m, DenyOnce:
		return c, nil
	}
	return "", fmt.Errorf("unknown approval choice %q (want allow_once, allow_15m or deny)", s)
}
