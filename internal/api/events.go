package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/lab"
)

const (
	sseRevalidationInterval = 5 * time.Second
	sseValidationTimeout    = 2 * time.Second
	sseWriteTimeout         = 5 * time.Second
)

// A stream's session is checked without extending its lifetime.
type sseStream struct {
	w         http.ResponseWriter
	rc        *http.ResponseController
	timer     *time.Timer
	ctx       context.Context
	auth      *auth.Service
	token     string
	userID    int64
	nextCheck time.Time
}

func (p *panel) startSSE(w http.ResponseWriter, r *http.Request) *sseStream {
	s := &sseStream{w: w, rc: http.NewResponseController(w), ctx: r.Context()}
	// The internal monitor uses a process-lifetime bearer, not a browser session.
	if r.URL.Path != "/api/interno/aovivo" || !p.internalAuthorized(r) {
		s.auth, s.token, s.userID = p.auth, sessionToken(r), requestUser(r).ID
		if s.auth == nil || s.token == "" || s.userID == 0 || !s.authorized() {
			http.Error(w, "sessão necessária", http.StatusUnauthorized)
			return nil
		}
		s.timer = time.NewTimer(time.Until(s.nextCheck))
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	if s.write([]byte("retry: 2000\n\n")) != nil {
		s.close()
		return nil
	}
	return s
}

func (s *sseStream) close() {
	if s.timer != nil {
		s.timer.Stop()
	}
}

func (s *sseStream) revalidation() <-chan time.Time {
	if s.timer != nil {
		return s.timer.C
	}
	return nil
}

func (s *sseStream) authorized() bool {
	if s.ctx.Err() != nil {
		return false
	}
	now := time.Now()
	if s.auth == nil || now.Before(s.nextCheck) {
		return true
	}
	ctx, cancel := context.WithTimeout(s.ctx, sseValidationTimeout)
	defer cancel()
	u, err := s.auth.ValidateSession(ctx, s.token)
	if err != nil || u.ID != s.userID {
		return false
	}
	s.nextCheck = now.Add(sseRevalidationInterval)
	if s.timer != nil {
		s.timer.Reset(time.Until(s.nextCheck))
	}
	return true
}

func (s *sseStream) write(data []byte) error {
	if !s.authorized() {
		return context.Canceled
	}
	// A slow client must not block the handler indefinitely between checks.
	if err := s.rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout)); err == nil {
		defer s.rc.SetWriteDeadline(time.Time{})
	}
	if _, err := s.w.Write(data); err != nil {
		return err
	}
	return s.rc.Flush()
}

func (s *sseStream) send(name, id string, data []byte) error {
	var b bytes.Buffer
	if id != "" {
		fmt.Fprintf(&b, "id: %s\n", id)
	}
	fmt.Fprintf(&b, "event: %s\n", name)
	for _, l := range bytes.Split(data, []byte("\n")) {
		b.WriteString("data: ")
		b.Write(bytes.TrimRight(l, "\r"))
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	return s.write(b.Bytes())
}

func (s *sseStream) keepAlive() error { return s.write([]byte(": ping\n\n")) }

// events follows a run live, as JSON: "estado" carries the run and its queue
// position, "log" the new log lines already classified, and "fim" signals the end
// (the page fetches the report). Each log event id is the file position sent so
// far; the browser returns it in Last-Event-ID when reconnecting.
func (p *panel) events(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sub, cancel := p.lab.SubscribeEvents(id)
	defer cancel()
	// Subscribe before reading: anything written afterwards arrives via the subscription.
	e, err := p.lab.LoadRun(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	pos, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if err != nil {
		pos, _ = strconv.ParseInt(r.URL.Query().Get("pos"), 10, 64)
	}
	reader := &logReader{file: filepath.Join(p.lab.RunDir(id), "log.txt"), read: max(pos, 0)}
	reader.catchUp()

	sse := p.startSSE(w, r)
	if sse == nil {
		return
	}
	defer sse.close()
	var omitted int64 // the omitted-chunk notice goes out on every new cut
	sendLog := func(all bool) error {
		lines, upTo := reader.lines(all)
		if len(lines) == 0 && reader.omitted == omitted {
			return nil
		}
		data, err := json.Marshal(map[string]any{"linhas": lines, "cortado": reader.omitted > omitted})
		if err != nil {
			return err
		}
		omitted = reader.omitted
		return sse.send("log", strconv.FormatInt(upTo, 10), data)
	}
	sendState := func() error {
		data, err := json.Marshal(map[string]any{"execucao": toJSON(e), "posicao": p.lab.QueuePosition(e.ID)})
		if err != nil {
			return err
		}
		return sse.send("estado", "", data)
	}
	finish := func() {
		if sendLog(true) == nil {
			_ = sse.send("fim", "", []byte("fim"))
		}
	}

	if sendLog(!e.Active()) != nil || sendState() != nil {
		return
	}
	if !e.Active() {
		finish()
		return
	}

	// Logs arrive in bursts (build, k6): batch for a moment before sending.
	var batch <-chan time.Time
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-p.done:
			return
		case <-sse.revalidation():
			if !sse.authorized() {
				return
			}
		case <-ping.C:
			if sse.keepAlive() != nil {
				return
			}
		case <-batch:
			batch = nil
			if sendLog(false) != nil {
				return
			}
		case ev, ok := <-sub:
			if !ok {
				return // fell behind; the browser reconnects and resumes via Last-Event-ID
			}
			if ev.Log != nil {
				reader.receive(ev.Pos, ev.Log)
				if batch == nil {
					batch = time.After(150 * time.Millisecond)
				}
				continue
			}
			if ev.ID != e.ID {
				// Another run changed: the queue position may have moved.
				if e.Status == lab.StatusQueued && sendState() != nil {
					return
				}
				continue
			}
			var updated lab.Run
			if json.Unmarshal(ev.State, &updated) != nil {
				continue
			}
			updated.Params.Normalize(updated.DB)
			e = &updated
			if !e.Active() {
				finish()
				return
			}
			if sendLog(false) != nil || sendState() != nil {
				return
			}
		}
	}
}
