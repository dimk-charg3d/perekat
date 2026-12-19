package mcp

import (
	"context"
	"fmt"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// addPrompts registers reusable instructions for common agent tasks.
func (s *Server) addPrompts() {
	s.sdk.AddPrompt(&sdk.Prompt{
		Name: "collect-logs", Description: "Collect the logs of a device or a compute task.",
		Arguments: []*sdk.PromptArgument{
			{Name: "device", Description: "the device to collect from", Required: true},
			{Name: "path", Description: "a folder or file to read", Required: false},
		},
	}, s.promptCollectLogs)

	s.sdk.AddPrompt(&sdk.Prompt{
		Name: "transfer-between-devices", Description: "Copy files from one device to another.",
		Arguments: []*sdk.PromptArgument{
			{Name: "from", Description: "the source device", Required: true},
			{Name: "to", Description: "the destination device", Required: true},
			{Name: "paths", Description: "comma-separated absolute paths", Required: true},
			{Name: "dir", Description: "the destination folder", Required: false},
		},
	}, s.promptTransfer)

	s.sdk.AddPrompt(&sdk.Prompt{
		Name: "run-remote-build", Description: "Run an allowlisted compute recipe and watch it.",
		Arguments: []*sdk.PromptArgument{
			{Name: "recipe", Description: "the recipe name", Required: true},
			{Name: "args", Description: "JSON object of recipe inputs", Required: false},
		},
	}, s.promptBuild)

	s.sdk.AddPrompt(&sdk.Prompt{
		Name: "work-with-tablet", Description: "Look at a tablet and, when asked, drive its screen in order.",
		Arguments: []*sdk.PromptArgument{
			{Name: "device", Description: "the device id or name, or adb:<serial>", Required: false},
		},
	}, s.promptTablet)
}

func promptResult(req *sdk.GetPromptRequest, text string) *sdk.GetPromptResult {
	return &sdk.GetPromptResult{
		Description: req.Params.Name,
		Messages: []*sdk.PromptMessage{{
			Role:    "user",
			Content: &sdk.TextContent{Text: text},
		}},
	}
}

func (s *Server) promptCollectLogs(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
	device := req.Params.Arguments["device"]
	path := req.Params.Arguments["path"]
	text := fmt.Sprintf("Collect logs from device %q. Start with perekat_fs_list on a likely log folder", device)
	if path != "" {
		text += fmt.Sprintf(" (or read %q directly with perekat_fs_read)", path)
	}
	text += ", read files with perekat_fs_read using offset to page through big ones, and summarize errors with their file and line."
	return promptResult(req, text), nil
}

func (s *Server) promptTransfer(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
	from := req.Params.Arguments["from"]
	to := req.Params.Arguments["to"]
	paths := req.Params.Arguments["paths"]
	dir := req.Params.Arguments["dir"]
	text := fmt.Sprintf("Transfer %s from %q to %q with perekat_fs_transfer", paths, from, to)
	if dir != "" {
		text += fmt.Sprintf(" into %q", dir)
	}
	text += ". Check the result with perekat_fs_list on the destination; do not read the file contents yourself."
	return promptResult(req, text), nil
}

func (s *Server) promptBuild(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
	recipe := req.Params.Arguments["recipe"]
	args := req.Params.Arguments["args"]
	text := fmt.Sprintf("Run the compute recipe %q", recipe)
	if args != "" {
		text += " with args " + args
	}
	text += ": call perekat_compute_recipes first to check its inputs, then perekat_compute_submit, poll perekat_compute_status, read the output with perekat_compute_logs and stop it with perekat_compute_cancel if it goes wrong."
	return promptResult(req, text), nil
}

// promptTablet spells out the working order for a device with a screen: find
// it, look at it, and only then touch it.
func (s *Server) promptTablet(_ context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
	device := req.Params.Arguments["device"]
	text := "Work with a tablet or phone step by step: " +
		"1) call perekat_devices_list and pick the device - a paired Perekat device by id or name, or an Android tablet wired over adb as adb:<serial>; " +
		"2) call perekat_screen_capture with device=<the device> to see its screen; " +
		"3) to interact, call perekat_device_ui_tree to find the element and its bounds, then perekat_device_gesture with op=tap (x, y), op=swipe (x, y, x2, y2), op=key, op=back or op=text. " +
		"The device asks its owner before a gesture: do not repeat a refused one, and capture the screen again after it to see the result."
	if device != "" {
		text = fmt.Sprintf("The device is %q. ", device) + text
	}
	return promptResult(req, text), nil
}
