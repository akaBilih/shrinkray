// Package logbuf keeps recent log output in memory so the web UI can show it.
package logbuf

import (
	"strings"
	"sync"
)

// Buffer is an io.Writer that keeps the last lines written to it. A carriage
// return rewrites the current line, so ffmpeg's progress takes a single line.
type Buffer struct {
	mu      sync.Mutex
	max     int
	lines   []string
	current strings.Builder
	rewrite bool
}

// New returns a buffer holding at most max lines.
func New(max int) *Buffer {
	return &Buffer{max: max}
}

// Write never fails.
func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range p {
		switch c {
		case '\n':
			b.lines = append(b.lines, b.current.String())
			if len(b.lines) > b.max {
				b.lines = b.lines[len(b.lines)-b.max:]
			}
			b.current.Reset()
			b.rewrite = false
		case '\r':
			b.rewrite = true
		default:
			if b.rewrite {
				b.current.Reset()
				b.rewrite = false
			}
			// Guard against output that never ends a line.
			if b.current.Len() < 4096 {
				b.current.WriteByte(c)
			}
		}
	}
	return len(p), nil
}

// String returns the buffered text, including an unfinished last line.
func (b *Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.Join(b.lines, "\n")
	if b.current.Len() > 0 {
		if text != "" {
			text += "\n"
		}
		text += b.current.String()
	}
	return text
}

// Jobs keeps one buffer per job, forgetting the oldest beyond a limit.
type Jobs struct {
	mu      sync.Mutex
	max     int
	order   []string
	buffers map[string]*Buffer
}

// NewJobs returns a store for at most max jobs.
func NewJobs(max int) *Jobs {
	return &Jobs{max: max, buffers: make(map[string]*Buffer)}
}

// Start returns a fresh buffer for the job.
func (j *Jobs) Start(id string) *Buffer {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.buffers[id]; !ok {
		j.order = append(j.order, id)
		if len(j.order) > j.max {
			delete(j.buffers, j.order[0])
			j.order = j.order[1:]
		}
	}
	b := New(1000)
	j.buffers[id] = b
	return b
}

// Get returns the text logged for the job, if it is still held.
func (j *Jobs) Get(id string) (string, bool) {
	j.mu.Lock()
	b, ok := j.buffers[id]
	j.mu.Unlock()
	if !ok {
		return "", false
	}
	return b.String(), true
}

// Server holds the application log and Tasks the output of each job.
var (
	Server = New(2000)
	Tasks  = NewJobs(50)
)
