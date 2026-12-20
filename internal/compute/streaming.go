package compute

import (
	"os"
)

// LogSource says which stream a chunk came from.
type LogSource string

const (
	LogStdout LogSource = "stdout"
	LogStderr LogSource = "stderr"
)

// LogChunk is one live piece of a job's output. Offset is the position of the
// chunk in the combined log file, so a reader can resume there after a gap.
type LogChunk struct {
	Source LogSource
	Data   []byte
	Offset int64
}

// logSub is one live subscriber.
type logSub struct {
	ch chan LogChunk
}

// Stream subscribes to the live output of a task. The channel carries stdout
// and stderr chunks as the job writes them; it is closed when the job ends or
// the caller cancels the subscription. A subscriber that cannot keep up is
// disconnected rather than slowing the job; read Logs from its last Offset to
// catch up. History before the subscription is not replayed: use Logs for it.
func (m *Manager) Stream(id string) (<-chan LogChunk, func(), error) {
	m.mu.Lock()
	mj, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return nil, nil, os.ErrNotExist
	}
	return mj.subscribe()
}

func (mj *managedJob) subscribe() (<-chan LogChunk, func(), error) {
	mj.logMu.Lock()
	defer mj.logMu.Unlock()
	if mj.logClosed {
		ch := make(chan LogChunk)
		close(ch)
		return ch, func() {}, nil
	}
	id := mj.nextSub
	mj.nextSub++
	sub := &logSub{ch: make(chan LogChunk, 64)}
	mj.subs[id] = sub
	cancel := func() {
		mj.logMu.Lock()
		defer mj.logMu.Unlock()
		mj.removeSubLocked(id)
	}
	return sub.ch, cancel, nil
}

func (mj *managedJob) removeSubLocked(id int) {
	sub, ok := mj.subs[id]
	if !ok {
		return
	}
	close(sub.ch)
	delete(mj.subs, id)
}

// closeLog stops the log and ends every subscription. It is safe to call more
// than once.
func (mj *managedJob) closeLog() {
	mj.logMu.Lock()
	defer mj.logMu.Unlock()
	if mj.logClosed {
		return
	}
	mj.logClosed = true
	if mj.log != nil {
		mj.log.Close()
		mj.log = nil
	}
	for id := range mj.subs {
		mj.removeSubLocked(id)
	}
}

// logSink writes one stream to the shared log file and fans the chunk out to
// the subscribers. Both streams write through the same mutex, so the bytes in
// the file are exactly the order the chunks were published in.
type logSink struct {
	mj     *managedJob
	source LogSource
}

func (s *logSink) Write(p []byte) (int, error) {
	mj := s.mj
	mj.logMu.Lock()
	defer mj.logMu.Unlock()
	if mj.logClosed || mj.log == nil {
		// The job is over; drop late writes instead of failing the process.
		return len(p), nil
	}
	n, err := mj.log.Write(p)
	start := mj.offset
	mj.offset += int64(n)
	if n > 0 {
		data := append([]byte(nil), p[:n]...)
		chunk := LogChunk{Source: s.source, Data: data, Offset: start}
		for id, sub := range mj.subs {
			select {
			case sub.ch <- chunk:
			default:
				// A stuck reader must not block the job.
				mj.removeSubLocked(id)
			}
		}
	}
	return n, err
}
