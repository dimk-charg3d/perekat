package compute

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

// Telemetry is a light, point-in-time view of one compute node. It is cheap
// enough to gather often: a load average, the free memory, whether a GPU or an
// Ollama server is present, and the round-trip time to the node.
type Telemetry struct {
	Load1    float64       `json:"load1"`
	CPUCount int           `json:"cpuCount"`
	MemTotal int64         `json:"memTotal"`
	MemFree  int64         `json:"memFree"`
	GPU      bool          `json:"gpu"`
	Ollama   bool          `json:"ollama"`
	RTT      time.Duration `json:"rtt"`
	At       time.Time     `json:"at"`
}

// Load is the CPU load normalised to one core: 0 is idle, 1 is every core
// busy.
func (t Telemetry) Load() float64 {
	if t.CPUCount <= 0 {
		return clamp01(t.Load1)
	}
	return clamp01(t.Load1 / float64(t.CPUCount))
}

// AvailableCPU is the number of cores that are probably free right now.
func (t Telemetry) AvailableCPU() float64 {
	n := t.CPUCount
	if n <= 0 {
		n = 1
	}
	return float64(n) * (1 - t.Load())
}

// MemFreeFraction is the share of memory that is free, 0.5 when the node did
// not report memory at all.
func (t Telemetry) MemFreeFraction() float64 {
	if t.MemTotal <= 0 {
		return 0.5
	}
	return clamp01(float64(t.MemFree) / float64(t.MemTotal))
}

// Requirements asks for a node that can take a job.
type Requirements struct {
	CPU    float64
	Mem    int64
	GPU    bool
	Ollama bool
	// MaxRTT rejects nodes slower than this; zero ignores RTT.
	MaxRTT time.Duration
}

// Fits reports whether the node can probably run a job with these needs.
func (t Telemetry) Fits(req Requirements) bool {
	if req.GPU && !t.GPU {
		return false
	}
	if req.Ollama && !t.Ollama {
		return false
	}
	if req.Mem > 0 && (t.MemTotal <= 0 || t.MemFree < req.Mem) {
		return false
	}
	if req.CPU > 0 && t.AvailableCPU() < req.CPU {
		return false
	}
	if req.MaxRTT > 0 && t.RTT > req.MaxRTT {
		return false
	}
	return true
}

// Score ranks a node for a job: the freest and closest wins. A node that does
// not fit scores -Inf. The formula is deliberately simple and documented so
// that a choice can be explained: idle CPU counts most, then free memory,
// then capabilities and latency.
func (t Telemetry) Score(req Requirements) float64 {
	if !t.Fits(req) {
		return math.Inf(-1)
	}
	score := (1-t.Load())*4 + t.MemFreeFraction()*3
	if t.GPU {
		score++
	}
	if t.Ollama {
		score += 0.5
	}
	if req.GPU {
		score += 0.5
	}
	if req.Ollama {
		score += 0.25
	}
	// RTT is a penalty: 100ms costs 0.1, and a node above 10s is no better
	// than one at 10s.
	if t.RTT > 0 {
		score -= math.Min(t.RTT.Seconds(), 10)
	}
	return score
}

func clamp01(v float64) float64 {
	switch {
	case v < 0 || math.IsNaN(v):
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}

// Node is one compute peer: its identity, the last telemetry and how many
// jobs it is already running for us.
type Node struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Telemetry Telemetry `json:"telemetry"`
	Busy      int       `json:"busy,omitempty"`
}

// Registry is the thread-safe set of known compute peers. Probes and remote
// compute handlers update it; a dispatcher reads it to choose a node.
type Registry struct {
	mu    sync.RWMutex
	nodes map[string]Node
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{nodes: map[string]Node{}}
}

// Update stores the latest view of a node. An empty ID is ignored.
func (r *Registry) Update(n Node) {
	if r == nil || n.ID == "" {
		return
	}
	r.mu.Lock()
	r.nodes[n.ID] = n
	r.mu.Unlock()
}

// Remove forgets a node that went away.
func (r *Registry) Remove(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.nodes, id)
	r.mu.Unlock()
}

// Get returns one node.
func (r *Registry) Get(id string) (Node, bool) {
	if r == nil {
		return Node{}, false
	}
	r.mu.RLock()
	n, ok := r.nodes[id]
	r.mu.RUnlock()
	return n, ok
}

// List returns every node, sorted by ID.
func (r *Registry) List() []Node {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]Node, 0, len(r.nodes))
	for _, n := range r.nodes {
		out = append(out, n)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Pick chooses the freest node that fits the requirements. Ties go to the
// lower ID so a choice is reproducible.
func (r *Registry) Pick(req Requirements) (Node, bool) {
	if r == nil {
		return Node{}, false
	}
	r.mu.RLock()
	nodes := make([]Node, 0, len(r.nodes))
	for _, n := range r.nodes {
		nodes = append(nodes, n)
	}
	r.mu.RUnlock()

	best := Node{}
	bestScore := math.Inf(-1)
	for _, n := range nodes {
		if !n.Telemetry.Fits(req) {
			continue
		}
		score := n.Telemetry.Score(req) - float64(n.Busy)*0.25
		if score > bestScore || (score == bestScore && n.ID < best.ID) {
			best, bestScore = n, score
		}
	}
	if best.ID == "" {
		return Node{}, false
	}
	return best, true
}

// Dispatcher sends a job to the freest peer that can take it.
type Dispatcher struct {
	Registry *Registry
	// Open returns the stream mux of one node.
	Open func(nodeID string) (RemoteMux, bool)
}

// ErrNoNode means no known peer fits the job.
var ErrNoNode = errors.New("compute: no peer can take the job")

// Pick chooses a node for the job.
func (d *Dispatcher) Pick(req Requirements) (Node, bool) {
	if d == nil || d.Registry == nil {
		return Node{}, false
	}
	return d.Registry.Pick(req)
}

// Submit picks a node, opens its compute stream and submits the recipe there.
// It returns the task and the node that took it.
func (d *Dispatcher) Submit(ctx context.Context, req SubmitRequest, needs Requirements) (Task, Node, error) {
	node, ok := d.Pick(needs)
	if !ok {
		return Task{}, Node{}, ErrNoNode
	}
	if d.Open == nil {
		return Task{}, Node{}, fmt.Errorf("compute: no stream opener for node %q", node.ID)
	}
	mux, ok := d.Open(node.ID)
	if !ok {
		return Task{}, Node{}, fmt.Errorf("compute: node %q is not reachable", node.ID)
	}
	task, err := (&RemoteClient{Mux: mux}).Submit(ctx, req)
	if err != nil {
		return Task{}, node, err
	}
	task.Node = node.ID
	return task, node, nil
}

// SchedulerConfig bounds the work of one device: how many jobs run at once,
// how many wait, and how much CPU and memory they may reserve. Zero means no
// limit for that dimension.
type SchedulerConfig struct {
	MaxConcurrent int
	MaxQueue      int
	// Recipes caps the concurrent jobs of one recipe by name.
	Recipes map[string]int
	CPU     float64 // cores
	Mem     int64   // bytes
}

func (c SchedulerConfig) clone() SchedulerConfig {
	out := c
	if c.Recipes != nil {
		out.Recipes = make(map[string]int, len(c.Recipes))
		for k, v := range c.Recipes {
			out.Recipes[k] = v
		}
	}
	return out
}

// Queue errors.
var (
	ErrQueueFull = errors.New("compute: the queue is full")
	ErrTooLarge  = errors.New("compute: the job needs more resources than this device has")
)

// QueueItem is one job waiting for a slot.
type QueueItem struct {
	ID        string
	Recipe    string
	Priority  int
	Seq       uint64
	Limits    Limits
	CreatedAt time.Time
}

// SchedulerStats is a snapshot of the queue.
type SchedulerStats struct {
	Queued  int     `json:"queued"`
	Running int     `json:"running"`
	UsedCPU float64 `json:"usedCpu"`
	UsedMem int64   `json:"usedMem"`
}

// Scheduler is a priority queue with admission control. Higher priority runs
// first; equal priorities run in submission order. A job is admitted only if
// it fits the concurrency, per-recipe and CPU/memory budgets.
type Scheduler struct {
	mu        sync.Mutex
	cfg       SchedulerConfig
	seq       uint64
	queued    []*QueueItem
	running   map[string]*QueueItem
	perRecipe map[string]int
	usedCPU   float64
	usedMem   int64
}

// NewScheduler returns a scheduler with the given limits.
func NewScheduler(cfg SchedulerConfig) *Scheduler {
	return &Scheduler{
		cfg:       cfg.clone(),
		running:   map[string]*QueueItem{},
		perRecipe: map[string]int{},
	}
}

// Config returns a copy of the limits.
func (s *Scheduler) Config() SchedulerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.clone()
}

// Enqueue adds a job to the queue. It rejects a duplicate, a full queue, and
// a job that alone needs more CPU or memory than the device has.
func (s *Scheduler) Enqueue(it *QueueItem) error {
	if it == nil || it.ID == "" {
		return errors.New("compute: a queue item needs an id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range s.queued {
		if q.ID == it.ID {
			return fmt.Errorf("compute: task %q is already queued", it.ID)
		}
	}
	if _, ok := s.running[it.ID]; ok {
		return fmt.Errorf("compute: task %q is already running", it.ID)
	}
	if s.cfg.MaxQueue > 0 && len(s.queued) >= s.cfg.MaxQueue {
		return ErrQueueFull
	}
	if s.cfg.CPU > 0 && it.Limits.CPU > s.cfg.CPU {
		return fmt.Errorf("%w: needs %g cores, this device has %g", ErrTooLarge, it.Limits.CPU, s.cfg.CPU)
	}
	if s.cfg.Mem > 0 && it.Limits.Mem > s.cfg.Mem {
		return fmt.Errorf("%w: needs %d bytes of memory, this device has %d", ErrTooLarge, it.Limits.Mem, s.cfg.Mem)
	}
	s.seq++
	it.Seq = s.seq
	if it.CreatedAt.IsZero() {
		it.CreatedAt = time.Now()
	}
	s.queued = append(s.queued, it)
	s.sortLocked()
	return nil
}

func (s *Scheduler) sortLocked() {
	sort.SliceStable(s.queued, func(i, j int) bool {
		if s.queued[i].Priority != s.queued[j].Priority {
			return s.queued[i].Priority > s.queued[j].Priority
		}
		return s.queued[i].Seq < s.queued[j].Seq
	})
}

// Next removes and returns the highest-priority job that fits right now. It
// returns false when nothing can start: the concurrency limit is reached or
// the waiting jobs need more CPU or memory than is free.
func (s *Scheduler) Next() (*QueueItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.MaxConcurrent > 0 && len(s.running) >= s.cfg.MaxConcurrent {
		return nil, false
	}
	for i, it := range s.queued {
		if !s.admissibleLocked(it) {
			continue
		}
		s.queued = append(s.queued[:i], s.queued[i+1:]...)
		s.running[it.ID] = it
		s.usedCPU += it.Limits.CPU
		s.usedMem += it.Limits.Mem
		s.perRecipe[it.Recipe]++
		return it, true
	}
	return nil, false
}

func (s *Scheduler) admissibleLocked(it *QueueItem) bool {
	if lim := s.cfg.Recipes[it.Recipe]; lim > 0 && s.perRecipe[it.Recipe] >= lim {
		return false
	}
	if s.cfg.CPU > 0 && s.usedCPU+it.Limits.CPU > s.cfg.CPU {
		return false
	}
	if s.cfg.Mem > 0 && s.usedMem+it.Limits.Mem > s.cfg.Mem {
		return false
	}
	return true
}

// Done releases the resources of a finished job.
func (s *Scheduler) Done(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.running[id]
	if !ok {
		return
	}
	delete(s.running, id)
	s.usedCPU -= it.Limits.CPU
	s.usedMem -= it.Limits.Mem
	if s.usedCPU < 0 {
		s.usedCPU = 0
	}
	if s.usedMem < 0 {
		s.usedMem = 0
	}
	if s.perRecipe[it.Recipe]--; s.perRecipe[it.Recipe] <= 0 {
		delete(s.perRecipe, it.Recipe)
	}
}

// Remove takes a job out of the queue, for a cancel. It reports whether the
// job was still waiting.
func (s *Scheduler) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, it := range s.queued {
		if it.ID == id {
			s.queued = append(s.queued[:i], s.queued[i+1:]...)
			return true
		}
	}
	return false
}

// Position is the 1-based place of a queued job, 0 when it is not queued.
func (s *Scheduler) Position(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, it := range s.queued {
		if it.ID == id {
			return i + 1
		}
	}
	return 0
}

// Stats returns a snapshot of the queue.
func (s *Scheduler) Stats() SchedulerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SchedulerStats{Queued: len(s.queued), Running: len(s.running), UsedCPU: s.usedCPU, UsedMem: s.usedMem}
}
