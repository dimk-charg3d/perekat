package mcp

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxClientTag bounds what a client name may add to a request summary and the
// audit line.
const maxClientTag = 80

// clientTag names the agent behind a request: clientInfo.name/version from the
// MCP initialization, or the same object in _meta for a stateless request.
// Every session is tagged with its own client, so two agents sharing one
// endpoint stay distinguishable in the permission broker's log.
func clientTag(req *sdk.CallToolRequest) string {
	if req == nil {
		return ""
	}
	// ClientInfo reads _meta for a stateless request and the session's
	// initialization otherwise.
	if info := req.ClientInfo(); info != nil {
		return sanitizeTag(info.Name, info.Version)
	}
	return ""
}

// sanitizeTag makes a client-supplied name safe to log: no control characters,
// a bounded length, and nothing that looks like a secret.
func sanitizeTag(name, version string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	version = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(version))
	tag := name
	if version != "" {
		if tag != "" {
			tag += "/"
		}
		tag += version
	}
	if len(tag) > maxClientTag {
		tag = tag[:maxClientTag] + "…"
	}
	if Sensitive(tag) {
		return ""
	}
	return tag
}

// cancelled turns an ended context into a tool error that says the work
// stopped, so a caller sees the cancellation instead of a partial answer.
func cancelled(ctx context.Context, what string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s cancelled: %w", what, err)
	}
	return nil
}

// await runs a call that does not take a context (an older local API method)
// and stops waiting when ctx ends. The call itself keeps running in the
// background until the API's own timeout, but the agent is not held by it.
func await[T any](ctx context.Context, fn func() (T, error)) (T, error) {
	type outcome struct {
		v   T
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		v, err := fn()
		ch <- outcome{v, err}
	}()
	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case o := <-ch:
		return o.v, o.err
	}
}
