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
	"sort"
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
	Priority    int            `json:"priority,omitempty"`
	QueuePos    int            `json:"queuePos,omitempty"`
	Node        string         `json:"node,omitempty"`
	CacheHit    bool           `json:"cacheHit,omitempty"`
}

// SubmitRequest asks for one recipe run. Priority orders the queue (higher
// runs first); Limits may only narrow what the recipe allows.
type SubmitRequest struct {
	Recipe   string            `json:"recipe"`
	Args     map[string]string `json:"args,omitempty"`
	Priority int               `json:"priority,omitempty"`
	Limits   *Limits           `json:"limits,omitempty"`
}

// Config tunes a manager.
type Config struct {
	Scheduler SchedulerConfig
	Cache     *ResultCache
}

// Manager owns the jobs of this device. Jobs outlive the call that started
// them and are cancelled by Cancel or Close.
type Manager struct {
	mu      sync.Mutex
	catalog *Catalog
	runner  *Runner
	dir     string
	jobs    map[string]*managedJob
	sched   *Scheduler
	cache   *ResultCache
	nodes   *Registry
	closed  bool
}

type managedJob struct {
	task   Task
	cancel context.CancelFunc
	done   chan struct{}
	job    *Job
	ctx    context.Context
	// key is the result-cache key, empty when caching is off.
	key string

	logMu     sync.Mutex
	log       *os.File
	logClosed bool
	offset    int64
	subs      map[int]*logSub
	nextSub   int
}

// NewManager returns a manager that keeps logs under dir, with no queue or
// resource limit.
func NewManager(catalog *Catalog, runner *Runner, dir string) (*Manager, error) {
	return NewManagerConfig(catalog, runner, dir, Config{})
}

// NewManagerConfig is NewManager with queue limits and an optional result
// cache.
func NewManagerConfig(catalog *Catalog, runner *Runner, dir string, cfg Config) (*Manager, error) {
	if catalog == nil || runner == nil {
		return nil, errors.New("compute: nil catalog or runner")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Manager{
		catalog: catalog,
		runner:  runner,
		dir:     dir,
		jobs:    map[string]*managedJob{},
		sched:   NewScheduler(cfg.Scheduler),
		cache:   cfg.Cache,
		nodes:   NewRegistry(),
	}, nil
}

// Catalog returns the recipes.
func (m *Manager) Catalog() *Catalog { return m.catalog }

// Scheduler returns the queue of this manager.
func (m *Manager) Scheduler() *Scheduler { return m.sched }

// SetCache installs or removes the result cache.
func (m *Manager) SetCache(c *ResultCache) {
	m.mu.Lock()
	m.cache = c
	m.mu.Unlock()
}

// Cache returns the result cache, or nil.
func (m *Manager) Cache() *ResultCache {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cache
}

// Nodes returns the registry of compute peers known to this manager.
func (m *Manager) Nodes() *Registry { return m.nodes }

// PickNode chooses the freest peer for a job. It is the local half of compute
// sharing: a dispatcher uses it before opening a remote stream.
func (m *Manager) PickNode(req Requirements) (Node, bool) {
	return m.nodes.Pick(req)
}

// Stats returns a snapshot of the queue.
func (m *Manager) Stats() SchedulerStats { return m.sched.Stats() }

// Submit resolves the recipe, then queues it. It starts as soon as a slot and
// its resources are free; a cached result finishes immediately.
func (m *Manager) Submit(req SubmitRequest) (Task, error) {
	job, err := m.catalog.Resolve(req.Recipe, req.Args)
	if err != nil {
		return Task{}, err
	}
	applyRequestLimits(job, req.Limits)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		os.RemoveAll(job.Dir)
		return Task{}, errors.New("compute: the manager is closed")
	}
	cache := m.cache
	m.mu.Unlock()

	var key string
	if cache != nil {
		if k, err := CacheKey(job.Recipe, job.Argv, req.Args); err == nil {
			key = k
			if entry, ok := cache.Get(key); ok {
				return m.submitCached(req, job, key, entry)
			}
		}
	}

	mj, err := m.createJob(req, job, key)
	if err != nil {
		return Task{}, err
	}
	item := &QueueItem{ID: mj.task.ID, Recipe: job.Recipe, Priority: req.Priority, Limits: job.Limits, CreatedAt: mj.task.CreatedAt}
	if err := m.sched.Enqueue(item); err != nil {
		m.mu.Lock()
		stillQueued := false
		if m.jobs[mj.task.ID] == mj {
			delete(m.jobs, mj.task.ID)
			stillQueued = mj.task.State == StateQueued
		}
		m.mu.Unlock()
		mj.cancel()
		mj.closeLog()
		os.RemoveAll(job.Dir)
		if stillQueued {
			close(mj.done)
		}
		return Task{}, err
	}
	m.mu.Lock()
	if mj.task.State != StateQueued {
		// A Cancel won the race while the item was being queued.
		m.sched.Remove(mj.task.ID)
		task := mj.task
		m.mu.Unlock()
		m.dispatch()
		return task, nil
	}
	mj.task.QueuePos = m.sched.Position(mj.task.ID)
	task := mj.task
	m.mu.Unlock()
	m.dispatch()
	return task, nil
}

// createJob records a queued task and opens its log.
func (m *Manager) createJob(req SubmitRequest, job *Job, key string) (*managedJob, error) {
	id := "t_" + randomID()
	logPath := filepath.Join(m.dir, id+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		os.RemoveAll(job.Dir)
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := Task{ID: id, Recipe: req.Recipe, State: StateQueued, CreatedAt: time.Now(), Priority: req.Priority}
	mj := &managedJob{
		task: task, cancel: cancel, done: make(chan struct{}), job: job, ctx: ctx,
		key: key, log: logFile, subs: map[int]*logSub{},
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel()
		logFile.Close()
		os.RemoveAll(job.Dir)
		return nil, errors.New("compute: the manager is closed")
	}
	m.jobs[id] = mj
	m.mu.Unlock()
	return mj, nil
}

// submitCached answers a submit from the result cache without running it. The
// finished task is materialised first and published only in its final state,
// so a concurrent Cancel can never race its completion.
func (m *Manager) submitCached(req SubmitRequest, job *Job, key string, entry CacheEntry) (Task, error) {
	defer os.RemoveAll(job.Dir)
	id := "t_" + randomID()
	logPath := filepath.Join(m.dir, id+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return Task{}, err
	}
	if len(entry.Log) > 0 {
		if _, err := logFile.Write(entry.Log); err != nil {
			logFile.Close()
			os.Remove(logPath)
			return Task{}, err
		}
	}
	if err := logFile.Close(); err != nil {
		os.Remove(logPath)
		return Task{}, err
	}
	artifacts := make([]ArtifactInfo, 0, len(entry.Artifacts))
	cleanup := func() {
		for _, a := range artifacts {
			os.Remove(a.Path)
		}
		os.Remove(logPath)
	}
	for i, a := range entry.Artifacts {
		base := filepath.Base(a.Name)
		path := filepath.Join(m.dir, fmt.Sprintf("%s-%d-%s", id, i, base))
		if err := os.WriteFile(path, a.Data, 0o600); err != nil {
			cleanup()
			return Task{}, err
		}
		artifacts = append(artifacts, ArtifactInfo{Name: base, Size: int64(len(a.Data)), Path: path})
	}

	now := time.Now()
	task := Task{
		ID: id, Recipe: req.Recipe, State: StateDone, CreatedAt: now, StartedAt: now, EndedAt: now,
		ExitCode: entry.ExitCode, OutputBytes: entry.OutputBytes, Artifacts: artifacts,
		Priority: req.Priority, CacheHit: true,
	}
	mj := &managedJob{
		task: task, cancel: func() {}, done: make(chan struct{}), key: key,
		logClosed: true, subs: map[int]*logSub{},
	}
	close(mj.done)
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cleanup()
		return Task{}, errors.New("compute: the manager is closed")
	}
	m.jobs[id] = mj
	m.mu.Unlock()
	return task, nil
}

// dispatch starts queued jobs while the scheduler admits them.
func (m *Manager) dispatch() {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		item, ok := m.sched.Next()
		if !ok {
			m.mu.Unlock()
			return
		}
		mj := m.jobs[item.ID]
		if mj == nil {
			m.sched.Done(item.ID)
			m.mu.Unlock()
			continue
		}
		if mj.task.State != StateQueued {
			// It was cancelled between the queue and this slot.
			m.sched.Done(item.ID)
			m.mu.Unlock()
			continue
		}
		mj.task.State = StateRunning
		mj.task.StartedAt = time.Now()
		mj.task.QueuePos = 0
		ctx := mj.ctx
		job := mj.job
		mj.job = nil
		m.mu.Unlock()
		go m.run(ctx, job, mj)
	}
}

func (m *Manager) run(ctx context.Context, job *Job, mj *managedJob) {
	defer close(mj.done)
	if job != nil {
		defer os.RemoveAll(job.Dir)
	}

	inout := IO{
		Stdout: &logSink{mj: mj, source: LogStdout},
		Stderr: &logSink{mj: mj, source: LogStderr},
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
	var res Result
	var err error
	if job != nil {
		res, err = m.runner.Run(ctx, job, inout)
	} else {
		err = errors.New("compute: the job disappeared before it ran")
	}
	mj.closeLog()

	m.mu.Lock()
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
	done := mj.task.State == StateDone
	key := mj.key
	cache := m.cache
	task := mj.task
	m.sched.Done(mj.task.ID)
	m.mu.Unlock()

	if done && cache != nil && key != "" {
		m.storeCache(cache, key, task)
	}
	m.dispatch()
}

// storeCache keeps a successful result for the next identical submit.
func (m *Manager) storeCache(cache *ResultCache, key string, task Task) {
	max := cache.MaxEntryBytes()
	entry := CacheEntry{Key: key, Recipe: task.Recipe, ExitCode: task.ExitCode, OutputBytes: task.OutputBytes}
	if max > 0 {
		logData, err := readAtMost(filepath.Join(m.dir, task.ID+".log"), max)
		if err != nil {
			return
		}
		entry.Log = logData
		max -= int64(len(logData))
		for _, a := range task.Artifacts {
			if max <= 0 {
				return
			}
			data, err := readAtMost(a.Path, max)
			if err != nil {
				return
			}
			max -= int64(len(data))
			entry.Artifacts = append(entry.Artifacts, CacheArtifact{Name: a.Name, Data: data})
		}
	}
	cache.Put(entry)
}

// readAtMost reads a whole file of at most limit bytes.
func readAtMost(path string, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, errCacheTooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errCacheTooLarge
	}
	return data, nil
}

// applyRequestLimits narrows a job with the caller's limits: a request may
// only lower CPU, memory, timeout and output, never raise the recipe's.
func applyRequestLimits(job *Job, req *Limits) {
	if job == nil || req == nil {
		return
	}
	if req.CPU > 0 && (job.Limits.CPU <= 0 || req.CPU < job.Limits.CPU) {
		job.Limits.CPU = req.CPU
	}
	if req.Mem > 0 && (job.Limits.Mem <= 0 || req.Mem < job.Limits.Mem) {
		job.Limits.Mem = req.Mem
	}
	if req.MaxOutputBytes > 0 && (job.Limits.MaxOutputBytes <= 0 || req.MaxOutputBytes < job.Limits.MaxOutputBytes) {
		job.Limits.MaxOutputBytes = req.MaxOutputBytes
	}
	if req.Timeout != "" {
		d, err := time.ParseDuration(req.Timeout)
		if err == nil && d > 0 {
			cur, err := job.Limits.Duration(0)
			if err != nil || cur <= 0 || d < cur {
				job.Limits.Timeout = req.Timeout
			}
		}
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
	task := mj.task
	if task.State == StateQueued {
		task.QueuePos = m.sched.Position(id)
	}
	return task, true
}

// List returns every task, newest first.
func (m *Manager) List() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.jobs))
	for id, mj := range m.jobs {
		task := mj.task
		if task.State == StateQueued {
			task.QueuePos = m.sched.Position(id)
		}
		out = append(out, task)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Logs reads the job's combined output from offset, at most max bytes. It
// reports whether more remains.
func (m *Manager) Logs(id string, offset int64, max int) ([]byte, bool, error) {
	m.mu.Lock()
	_, ok := m.jobs[id]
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
	return data[:n], more, nil
}

// Cancel stops a running job or drops a queued one.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mj, ok := m.jobs[id]
	if !ok {
		return fmt.Errorf("compute: no task %q", id)
	}
	return m.cancelLocked(mj)
}

// cancelLocked stops a job; m.mu must be held.
func (m *Manager) cancelLocked(mj *managedJob) error {
	switch mj.task.State {
	case StateDone, StateFailed, StateCanceled:
		return errors.New("compute: the task already finished")
	case StateQueued:
		m.sched.Remove(mj.task.ID)
		mj.task.State = StateCanceled
		mj.task.EndedAt = time.Now()
		mj.cancel()
		if mj.job != nil {
			os.RemoveAll(mj.job.Dir)
			mj.job = nil
		}
		mj.closeLog()
		close(mj.done)
		return nil
	default:
		mj.cancel()
		return nil
	}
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

// Close cancels every job and stops the queue.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	for _, mj := range m.jobs {
		if mj.task.State == StateQueued {
			_ = m.cancelLocked(mj)
		} else {
			mj.cancel()
		}
	}
	m.mu.Unlock()
}

func randomID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw[:])
}
