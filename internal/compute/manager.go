package compute

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// TaskState is the lifecycle of one compute job.
type TaskState string

const (
	StateQueued   TaskState = "queued"
	StateRunning  TaskState = "running"
	StateDone     TaskState = "done"
	StateFailed   TaskState = "failed"
	StateCanceled TaskState = "canceled"
)

// ArtifactInfo describes one file a job produced.
type ArtifactInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Path string `json:"path"`
}

// Task is the observable state of a job.
type Task struct {
	ID          string         `json:"id"`
	Recipe      string         `json:"recipe"`
	State       TaskState      `json:"state"`
	CreatedAt   time.Time      `json:"createdAt"`
	StartedAt   time.Time      `json:"startedAt,omitzero"`
	EndedAt     time.Time      `json:"endedAt,omitzero"`
	ExitCode    int            `json:"exitCode"`
	Error       string         `json:"error,omitempty"`
	OutputBytes int64          `json:"outputBytes,omitempty"`
	Truncated   bool           `json:"truncated,omitempty"`
	Artifacts   []ArtifactInfo `json:"artifacts,omitempty"`
}

// SubmitRequest asks for one recipe run.
type SubmitRequest struct {
	Recipe string            `json:"recipe"`
	Args   map[string]string `json:"args,omitempty"`
}

// Manager owns the jobs of this device. Jobs outlive the call that started
// them and are cancelled by Cancel or Close.
type Manager struct {
	mu      sync.Mutex
	catalog *Catalog
	runner  *Runner
	dir     string
	jobs    map[string]*managedJob
}

type managedJob struct {
	task   Task
	cancel context.CancelFunc
	log    *os.File
	done   chan struct{}
}

// NewManager returns a manager that keeps logs under dir.
func NewManager(catalog *Catalog, runner *Runner, dir string) (*Manager, error) {
	if catalog == nil || runner == nil {
		return nil, errors.New("compute: nil catalog or runner")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Manager{catalog: catalog, runner: runner, dir: dir, jobs: map[string]*managedJob{}}, nil
}

// Catalog returns the recipes.
func (m *Manager) Catalog() *Catalog { return m.catalog }

// Submit resolves the recipe and starts it in the background.
func (m *Manager) Submit(req SubmitRequest) (Task, error) {
	job, err := m.catalog.Resolve(req.Recipe, req.Args)
	if err != nil {
		return Task{}, err
	}
	id := "t_" + randomID()
	logPath := filepath.Join(m.dir, id+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		os.RemoveAll(job.Dir)
		return Task{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := Task{ID: id, Recipe: req.Recipe, State: StateQueued, CreatedAt: time.Now()}
	mj := &managedJob{task: task, cancel: cancel, log: logFile, done: make(chan struct{})}

	m.mu.Lock()
	m.jobs[id] = mj
	m.mu.Unlock()

	go m.run(ctx, job, mj)
	return task, nil
}

func (m *Manager) run(ctx context.Context, job *Job, mj *managedJob) {
	defer close(mj.done)
	defer os.RemoveAll(job.Dir)

	m.mu.Lock()
	mj.task.State = StateRunning
	mj.task.StartedAt = time.Now()
	m.mu.Unlock()

	inout := IO{
		Stdout: mj.log,
		Stderr: mj.log,
		Artifact: func(name string, r io.Reader) error {
			base := filepath.Base(name)
			m.mu.Lock()
			index := len(mj.task.Artifacts)
			m.mu.Unlock()
			path := filepath.Join(m.dir, fmt.Sprintf("%s-%d-%s", mj.task.ID, index, base))
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			n, err := io.Copy(f, r)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
			m.mu.Lock()
			mj.task.Artifacts = append(mj.task.Artifacts, ArtifactInfo{Name: base, Size: n, Path: path})
			m.mu.Unlock()
			return nil
		},
	}
	res, err := m.runner.Run(ctx, job, inout)
	mj.log.Close()

	m.mu.Lock()
	defer m.mu.Unlock()
	mj.task.EndedAt = time.Now()
	mj.task.ExitCode = res.ExitCode
	mj.task.OutputBytes = res.OutputBytes
	mj.task.Truncated = res.Truncated
	switch {
	case errors.Is(err, context.Canceled) || res.Canceled && ctx.Err() != nil:
		mj.task.State = StateCanceled
	case err != nil:
		mj.task.State = StateFailed
		mj.task.Error = err.Error()
	default:
		mj.task.State = StateDone
	}
}

// Status returns one task.
func (m *Manager) Status(id string) (Task, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, ok := m.jobs[id]
	if !ok {
		return Task{}, false
	}
	return mj.task, true
}

// List returns every task, newest first.
func (m *Manager) List() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.jobs))
	for _, mj := range m.jobs {
		out = append(out, mj.task)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].CreatedAt.After(out[j-1].CreatedAt); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// Logs reads the job's combined output from offset, at most max bytes. It
// reports whether more remains.
func (m *Manager) Logs(id string, offset int64, max int) ([]byte, bool, error) {
	m.mu.Lock()
	mj, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return nil, false, os.ErrNotExist
	}
	if offset < 0 {
		offset = 0
	}
	if max <= 0 {
		max = 64 << 10
	}
	if max > 1<<20 {
		max = 1 << 20
	}
	f, err := os.Open(filepath.Join(m.dir, id+".log"))
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, false, err
	}
	data := make([]byte, max+1)
	n, err := io.ReadFull(f, data)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	more := n > max
	if more {
		n = max
	}
	_ = mj
	return data[:n], more, nil
}

// Cancel stops a running job and everything it started.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	mj, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("compute: no task %q", id)
	}
	select {
	case <-mj.done:
		return errors.New("compute: the task already finished")
	default:
	}
	mj.cancel()
	return nil
}

// Wait blocks until a task finishes; it is meant for tests and shutdown.
func (m *Manager) Wait(ctx context.Context, id string) error {
	m.mu.Lock()
	mj, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("compute: no task %q", id)
	}
	select {
	case <-mj.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close cancels every job.
func (m *Manager) Close() {
	m.mu.Lock()
	jobs := make([]*managedJob, 0, len(m.jobs))
	for _, mj := range m.jobs {
		jobs = append(jobs, mj)
	}
	m.mu.Unlock()
	for _, mj := range jobs {
		mj.cancel()
	}
}

func randomID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw[:])
}
