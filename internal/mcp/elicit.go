package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// errDeclined is the answer of a person who said no in the client's own dialog.
var errDeclined = errors.New("declined by the person at the MCP client")

// confirmSchema is the only elicitation this server ever sends: a yes/no and an
// optional short note. It has no field for a password, a key or a token, and the
// note is redacted before it is used.
var confirmSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"confirm": map[string]any{
			"type":        "boolean",
			"title":       "Proceed",
			"description": "true to carry the action out, false to stop",
		},
		"note": map[string]any{
			"type":        "string",
			"title":       "Why",
			"description": "optional reason, at most 200 characters; never enter a password, key or token",
			"maxLength":   200,
		},
	},
	"required": []string{"confirm"},
}

// confirmAction asks the person a non-secret question before an irreversible
// action. It is a courtesy on top of the permission broker, never a
// replacement: when the client cannot ask (no session, no elicitation support,
// or a 2026 protocol that forbids server-initiated requests) the action goes on
// to the broker, which still asks the owner.
//
// A decline stops the action with errDeclined. A note that looks like a secret
// is dropped, not echoed.
func confirmAction(ctx context.Context, req *sdk.CallToolRequest, message string) error {
	if req == nil || req.Session == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	res, err := req.Session.Elicit(ctx, &sdk.ElicitParams{
		Mode:            "form",
		Message:         message,
		RequestedSchema: confirmSchema,
	})
	if err != nil {
		// The client does not support elicitation, or the protocol version
		// forbids a server-initiated request: the broker remains the gate.
		return nil
	}
	if res == nil {
		return nil
	}
	switch res.Action {
	case "accept":
		ok, _ := res.Content["confirm"].(bool)
		if !ok {
			return errDeclined
		}
		return nil
	case "decline":
		return errDeclined
	case "cancel":
		return fmt.Errorf("%w: the question was dismissed", errDeclined)
	default:
		return nil
	}
}

// confirmNote returns the redacted note of an accepted confirmation, for a
// summary line. It is never written to the audit log.
func confirmNote(req *sdk.CallToolRequest, note string) string {
	note = strings.TrimSpace(note)
	if note == "" {
		return ""
	}
	if Sensitive(note) {
		return "[redacted]"
	}
	if len(note) > 200 {
		note = note[:200] + "…"
	}
	return note
}
