// Package doctor checks the parts a Perekat installation depends on and
// repairs the safe ones.
//
// A check either finds nothing (ok), finds something the person should know
// about (warn), finds something that breaks a feature (fail), was repaired
// (fixed) or could not be judged (skipped). Every problem carries a ready
// command that would fix it.
//
// Only repairs that cannot lose data or change what the device is (creating a
// directory, tightening permissions, removing a stale socket, rewriting an MCP
// client entry through the existing installer) run under --fix. Anything that
// changes identity, opens a firewall, grants Android permissions or starts a
// service is only reported.
package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

// Status is the outcome of one check.
type Status string

const (
	// StatusOK means the check found nothing to do.
	StatusOK Status = "ok"
	// StatusWarn means something is missing or misconfigured but Perekat can
	// still run.
	StatusWarn Status = "warn"
	// StatusFail means a feature cannot work until this is fixed.
	StatusFail Status = "fail"
	// StatusFixed means --fix repaired the problem in this run.
	StatusFixed Status = "fixed"
	// StatusSkipped means the check could not be judged on this machine.
	StatusSkipped Status = "skipped"
)

// Check is one entry of the report and one object of the --json document.
type Check struct {
	ID      string         `json:"id"`
	Status  Status         `json:"status"`
	Message string         `json:"message"`
	Fix     string         `json:"fix,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

// Summary counts the checks by status.
type Summary struct {
	Total   int `json:"total"`
	OK      int `json:"ok"`
	Warn    int `json:"warn"`
	Fail    int `json:"fail"`
	Fixed   int `json:"fixed"`
	Skipped int `json:"skipped"`
	// Problems is warn + fail: everything still needing attention.
	Problems int `json:"problems"`
}

// Report is the whole run, and the --json document.
type Report struct {
	Checks  []Check `json:"checks"`
	Summary Summary `json:"summary"`
}

// Options adjust a run.
type Options struct {
	// Fix repairs the safe problems. Dangerous ones are never repaired,
	// whatever the caller asks.
	Fix bool
	// Check limits the run to these ids. Empty runs everything.
	Check []string
	// Timeout bounds one check. Zero means DefaultTimeout.
	Timeout time.Duration
}

// DefaultTimeout bounds one check: a hung adb server or firewall command must
// not stall the whole report.
const DefaultTimeout = 5 * time.Second

// result is a Check plus the repair the engine may run under --fix.
type result struct {
	Check
	// repair is the safe repair. A nil repair means the problem is only
	// reported, even with --fix.
	repair func(context.Context, *Env) error
}

// definition is one registered check.
type definition struct {
	id  string
	run func(context.Context, *Env) result
}

// definitions is the ordered list of checks. Keeping it here makes the report
// stable and lets --check name every entry.
var definitions = []definition{
	{"adb", checkADB},
	{"android-permissions", checkAndroidPermissions},
	{"network", checkNetwork},
	{"firewall", checkFirewall},
	{"mdns", checkMDNS},
	{"llm-ports", checkLLMPorts},
	{"certificates", checkCertificates},
	{"shares", checkShares},
	{"mcp-config", checkMCPConfig},
	{"disk-space", checkDiskSpace},
	{"versions", checkVersions},
	{"socket", checkSocket},
	{"permissions", checkPermissions},
	{"settings", checkSettings},
	{"agent-policy", checkAgentPolicy},
}

// IDs lists the check ids in report order.
func IDs() []string {
	ids := make([]string, 0, len(definitions))
	for _, def := range definitions {
		ids = append(ids, def.id)
	}
	return ids
}

// Run executes the selected checks. With opts.Fix a safe repair runs, then
// its check runs again: the entry becomes "fixed" only when the second look is
// clean, so a repair that did not help is reported honestly.
func Run(ctx context.Context, env *Env, opts Options) Report {
	if env == nil {
		env = DefaultEnv()
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	selected := map[string]bool{}
	for _, id := range opts.Check {
		selected[id] = true
	}
	report := Report{Checks: []Check{}}
	for _, def := range definitions {
		if len(selected) > 0 && !selected[def.id] {
			continue
		}
		report.Checks = append(report.Checks, runOne(ctx, env, def, opts.Fix, timeout))
	}
	report.Summary = summarize(report.Checks)
	return report
}

// runOne runs one check, and its repair when asked.
func runOne(ctx context.Context, env *Env, def definition, fix bool, timeout time.Duration) Check {
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res := def.run(checkCtx, env)
	if !fix || res.repair == nil || res.Status == StatusOK || res.Status == StatusSkipped {
		return res.Check
	}
	if err := res.repair(checkCtx, env); err != nil {
		if res.Details == nil {
			res.Details = map[string]any{}
		}
		res.Details["fixError"] = err.Error()
		return res.Check
	}
	again := def.run(checkCtx, env)
	if again.Status == StatusOK {
		again.Status = StatusFixed
		again.Fix = res.Fix
		if again.Message == "" {
			again.Message = res.Message
		} else {
			again.Message = "fixed: " + again.Message
		}
	}
	return again.Check
}

// summarize counts a report.
func summarize(checks []Check) Summary {
	s := Summary{Total: len(checks)}
	for _, c := range checks {
		switch c.Status {
		case StatusOK:
			s.OK++
		case StatusWarn:
			s.Warn++
		case StatusFail:
			s.Fail++
		case StatusFixed:
			s.Fixed++
		case StatusSkipped:
			s.Skipped++
		}
	}
	s.Problems = s.Warn + s.Fail
	return s
}

// WriteJSON writes the report as the --json document.
func WriteJSON(w io.Writer, report Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

// WriteText writes the human report.
func WriteText(w io.Writer, report Report) {
	for _, c := range report.Checks {
		fmt.Fprintf(w, "[%s] %s: %s\n", c.Status, c.ID, c.Message)
		if c.Fix != "" && c.Status != StatusOK && c.Status != StatusFixed {
			fmt.Fprintf(w, "       fix: %s\n", c.Fix)
		}
	}
	s := report.Summary
	fmt.Fprintf(w, "\n%d checks: %d ok, %d warn, %d fail, %d fixed, %d skipped\n", s.Total, s.OK, s.Warn, s.Fail, s.Fixed, s.Skipped)
	if s.Problems > 0 {
		fmt.Fprintln(w, "run `perekat doctor --fix` to repair the safe problems")
	}
}

// newResult starts a check result with an id and an empty details map.
func newResult(id string) result {
	return result{Check: Check{ID: id, Details: map[string]any{}}}
}

// detail sets one details key, creating the map when needed.
func (r *result) detail(key string, value any) {
	if r.Details == nil {
		r.Details = map[string]any{}
	}
	r.Details[key] = value
}

// finish sets the status and message and returns the result.
func (r result) finish(status Status, format string, args ...any) result {
	r.Status = status
	r.Message = fmt.Sprintf(format, args...)
	return r
}

// has reports whether every wanted bit is allowed: extra permission bits are
// a problem, missing ones are not.
func tooOpen(mode, want os.FileMode) bool {
	return mode.Perm()&^want != 0
}
