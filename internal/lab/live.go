package lab

import (
	"bytes"
	"os"
	"sync"
)

// Event represents a change in a run: the newly saved state or a chunk
// of log.txt (along with its byte offset in the file).
type Event struct {
	ID    string
	State []byte
	Log   []byte
	Pos   int64
}

// SubscribeEvents follows state changes and log output for the given run ID.
// The returned function cancels the subscription and must be called by the consumer.
func (l *Lab) SubscribeEvents(id string) (<-chan Event, func()) {
	s := l.events.subscribe(id)
	return s.c, func() { l.events.unsubscribe(s) }
}

type subscription struct {
	id string // receives log chunks only for this run; state changes come from all runs
	c  chan Event
}

// eventHub distributes updates to open dashboard pages (SSE). The zero value
// is ready to use so tests can construct Lab without initializing it.
type eventHub struct {
	mu          sync.Mutex
	subscribers map[*subscription]struct{}
}

func (c *eventHub) subscribe(id string) *subscription {
	s := &subscription{id: id, c: make(chan Event, 256)}
	c.mu.Lock()
	if c.subscribers == nil {
		c.subscribers = map[*subscription]struct{}{}
	}
	c.subscribers[s] = struct{}{}
	c.mu.Unlock()
	return s
}

func (c *eventHub) unsubscribe(s *subscription) {
	c.mu.Lock()
	if _, ok := c.subscribers[s]; ok {
		delete(c.subscribers, s)
		close(s.c)
	}
	c.mu.Unlock()
}

// publish never blocks execution: slow consumers lose their subscription, and
// the browser reconnects resuming the log from the offset of the last received event.
func (c *eventHub) publish(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for s := range c.subscribers {
		if ev.Log != nil && s.id != ev.ID {
			continue
		}
		select {
		case s.c <- ev:
		default:
			delete(c.subscribers, s)
			close(s.c)
		}
	}
}

// logWriter writes the run log and publishes each chunk with its file offset.
type logWriter struct {
	mu   sync.Mutex
	file *os.File
	pos  int64
	id   string
	hub  *eventHub
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.file.Write(p)
	if n > 0 {
		w.hub.publish(Event{ID: w.id, Log: bytes.Clone(p[:n]), Pos: w.pos})
		w.pos += int64(n)
	}
	return n, err
}
