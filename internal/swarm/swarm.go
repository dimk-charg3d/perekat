// Package swarm runs one job on many Android devices at once.
//
// The batch command uses it: devices are addressed in parallel with a bound,
// every device gets its own timeout, and one device's failure is recorded in
// its own result instead of stopping the others.
package swarm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Job is one device to run on.
type Job struct {
	// Serial is the adb serial, validated before it reaches a command line.
	Serial string
	// Alias is the name a person gave the device, for display.
	Alias string
	// Model is what adb printed, for display.
	Model string
}

// Result is one device's outcome. It is shaped for the --json report.
type Result struct {
	Serial     string `json:"serial"`
	Alias      string `json:"alias,omitempty"`
	Model      string `json:"model,omitempty"`
	OK         bool   `json:"ok"`
	TimedOut   bool   `json:"timedOut,omitempty"`
	DurationMS int64  `json:"durationMs"`
	// Summary is one line for the table.
	Summary string `json:"summary,omitempty"`
	// Output is what the command printed.
	Output string `json:"output,omitempty"`
	// Detail is operation-specific data: a status, a saved path, a command.
	Detail any    `json:"detail,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Options bound a run.
type Options struct {
	// Limit is how many devices may run at once; zero means all of them.
	Limit int
	// Timeout is per device, not for the whole run; zero means none.
	Timeout time.Duration
}

// Task is what runs on one device. An error marks that device failed; other
// devices keep running.
type Task func(ctx context.Context, job Job) (Result, error)

// Run calls task for every job and returns the results in the same order.
// A failing or slow device never cancels the others; the parent context
// cancels all of them.
func Run(ctx context.Context, jobs []Job, opt Options, task Task) []Result {
	results := make([]Result, len(jobs))
	if len(jobs) == 0 {
		return results
	}
	limit := opt.Limit
	if limit <= 0 || limit > len(jobs) {
		limit = len(jobs)
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Add(1)
		go func(i int, job Job) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[i] = Result{
					Serial: job.Serial, Alias: job.Alias, Model: job.Model,
					Error: ctx.Err().Error(),
				}
				return
			}
			defer func() { <-sem }()

			runCtx := ctx
			if opt.Timeout > 0 {
				var cancel context.CancelFunc
				runCtx, cancel = context.WithTimeout(ctx, opt.Timeout)
				defer cancel()
			}
			start := time.Now()
			res, err := task(runCtx, job)
			elapsed := time.Since(start)

			if res.Serial == "" {
				res.Serial = job.Serial
			}
			if res.Alias == "" {
				res.Alias = job.Alias
			}
			if res.Model == "" {
				res.Model = job.Model
			}
			if err != nil {
				if runCtx.Err() != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
					res.TimedOut = true
					err = fmt.Errorf("timeout after %s: %w", opt.Timeout, err)
				}
				res.OK = false
				res.Error = err.Error()
			} else {
				res.OK = true
			}
			res.DurationMS = elapsed.Milliseconds()
			results[i] = res
		}(i, job)
	}
	wg.Wait()
	return results
}

// Counts summarizes a run.
func Counts(results []Result) (ok, failed int) {
	for _, r := range results {
		if r.OK {
			ok++
		} else {
			failed++
		}
	}
	return ok, failed
}
