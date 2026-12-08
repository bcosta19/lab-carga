package lab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// StartQueue resumes pending runs and processes one run at a time:
// two simultaneous loads on the same machine would ruin both measurements.
func (l *Lab) StartQueue(ctx context.Context) <-chan struct{} {
	list := l.ListRuns()
	for i := len(list) - 1; i >= 0; i-- {
		e := list[i]
		switch e.Status {
		case StatusRunning:
			if err := e.Finish(StatusStopped, "o painel foi encerrado durante a execução", time.Now()); err != nil {
				log.Printf("encerrar execução %s: %v", e.ID, err)
				continue
			}
			if err := l.saveFinished(e); err != nil {
				log.Printf("salvar execução %s: %v", e.ID, err)
			}
		case StatusQueued:
			l.mu.Lock()
			l.queue = append(l.queue, e.ID)
			l.mu.Unlock()
		}
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			l.mu.Lock()
			if len(l.queue) == 0 || l.drainers > 0 {
				l.mu.Unlock()
				select {
				case <-ctx.Done():
					return
				case <-l.signal:
					continue
				}
			}
			if ctx.Err() != nil {
				l.mu.Unlock()
				return
			}
			id := l.queue[0]
			l.queue = l.queue[1:]
			cctx, cancel := context.WithCancel(ctx)
			current := &activeRun{id: id, cancel: cancel}
			l.current = current
			l.mu.Unlock()
			l.events.publish(Event{})
			l.process(ctx, cctx, current, nil)
			cancel()
			l.mu.Lock()
			l.current = nil
			l.mu.Unlock()
			l.events.publish(Event{})
		}
	}()
	return done
}

func (l *Lab) Enqueue(id string) {
	l.mu.Lock()
	l.queue = append(l.queue, id)
	l.mu.Unlock()
	l.events.publish(Event{})
	select {
	case l.signal <- struct{}{}:
	default:
	}
}

// StartDrain prevents new test runs from starting until released.
func (l *Lab) StartDrain() func() {
	l.mu.Lock()
	l.drainers++
	l.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.drainers--
			l.mu.Unlock()
			select {
			case l.signal <- struct{}{}:
			default:
			}
		})
	}
}

// FreezeForState atomically refuses busy labs and prevents new runs from being
// created, including automatic runs from repository sync. A persisted run that
// has not reached Enqueue yet counts as busy too.
func (l *Lab) FreezeForState() (func(), error) {
	return l.freeze("migração de estado", false, "há teste em andamento ou na fila: espere terminar ou cancele antes de migrar o estado")
}

// FreezeForUpdate is FreezeForState for replacing the binary. Runs waiting in the
// queue are kept (they resume after the restart) when allowQueued is set; a test
// in progress always refuses.
func (l *Lab) FreezeForUpdate(allowQueued bool) (func(), error) {
	msg := "há teste em andamento: espere terminar antes de atualizar"
	if !allowQueued {
		msg = "há teste em andamento ou na fila: espere terminar ou cancele antes de atualizar"
	}
	return l.freeze("atualização do laboratório", allowQueued, msg)
}

func (l *Lab) freeze(reason string, allowQueued bool, busy string) (func(), error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frozenFor != "" {
		return nil, errors.New(l.frozenFor + " já em andamento")
	}
	statuses := []any{StatusQueued, StatusRunning}
	if allowQueued {
		statuses = []any{StatusRunning}
	}
	var pending int
	query := "SELECT count(*) FROM execucoes WHERE status IN (?" + strings.Repeat(", ?", len(statuses)-1) + ")"
	if err := l.DB.DB.QueryRow(query, statuses...).Scan(&pending); err != nil {
		return nil, err
	}
	if l.current != nil || (!allowQueued && len(l.queue) != 0) || pending != 0 {
		return nil, errors.New(busy)
	}
	l.frozenFor = reason
	l.drainers++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.frozenFor = ""
			l.drainers--
			l.mu.Unlock()
			select {
			case l.signal <- struct{}{}:
			default:
			}
		})
	}, nil
}

// Running reports whether a test is executing and how many wait in the queue.
func (l *Lab) Running() (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.current != nil, len(l.queue)
}

func (l *Lab) DrainState() (bool, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id := ""
	if l.current != nil {
		id = l.current.id
	}
	return l.drainers > 0, id
}

// QueuePosition returns 1 for the next run to execute, or 0 if not queued.
func (l *Lab) QueuePosition(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, f := range l.queue {
		if f == id {
			return i + 1
		}
	}
	return 0
}

func (l *Lab) Cancel(id string) error {
	l.mu.Lock()
	for i, f := range l.queue {
		if f == id {
			e, err := l.LoadRun(id)
			if err == nil {
				err = e.Finish(StatusCanceled, "cancelada antes de começar", time.Now())
			}
			if err == nil {
				err = l.Save(e)
			}
			if err != nil {
				l.mu.Unlock()
				return err
			}
			l.queue = append(l.queue[:i], l.queue[i+1:]...)
			l.events.publish(Event{})
			l.mu.Unlock()
			if l.OnRunFinished != nil {
				l.OnRunFinished(e)
			}
			return nil
		}
	}
	if l.current != nil && l.current.id == id {
		l.current.canceled = true
		l.current.cancel()
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()
	return errors.New("a execução não está na fila nem rodando")
}

// Notify only after the terminal state has been persisted.
func (l *Lab) saveFinished(e *Run) error {
	if err := l.Save(e); err != nil {
		return err
	}
	if l.OnRunFinished != nil && e.Status != StatusStopped {
		l.OnRunFinished(e)
	}
	return nil
}

// lock ensures only one run executes at a time across both the dashboard and CLI.
func (l *Lab) lock(ctx context.Context, log io.Writer) (func(), error) {
	f, err := os.OpenFile(filepath.Join(l.dataDir, "lab.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	warned := false
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if !warned {
			fmt.Fprintln(log, "Outra execução está rodando; aguardando ela terminar...")
			warned = true
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// process executes a run from start to finish, always tearing down the environment.
// out receives a copy of the log (the terminal, when invoked from CLI).
func (l *Lab) process(ctx, cctx context.Context, current *activeRun, out io.Writer) {
	id := current.id
	e, err := l.LoadRun(id)
	if err != nil || e.Status != StatusQueued {
		return
	}
	file, err := os.OpenFile(filepath.Join(l.RunDir(id), "log.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		if finishErr := e.Finish(StatusFailed, err.Error(), time.Now()); finishErr != nil {
			log.Printf("encerrar execução %s: %v", id, finishErr)
			return
		}
		if saveErr := l.saveFinished(e); saveErr != nil {
			log.Printf("salvar execução %s: %v", id, saveErr)
		}
		return
	}
	defer file.Close()
	var size int64
	if st, err := file.Stat(); err == nil {
		size = st.Size()
	}
	var log io.Writer = &logWriter{file: file, pos: size, id: id, hub: &l.events}
	if out != nil {
		log = io.MultiWriter(log, out)
	}

	unlock, err := l.lock(cctx, log)
	if err == nil {
		defer unlock()
		if err = e.start(time.Now()); err == nil {
			l.Save(e)
			if l.Demo {
				err = l.executeDemo(cctx, e, log)
			} else {
				err = l.execute(cctx, e, log)
			}
		}
	}

	end := time.Now()
	l.mu.Lock()
	canceled := current.canceled
	l.mu.Unlock()
	// Order matters: a cancel from the panel also cancels the context.
	status, reason := StatusDone, ""
	switch {
	case canceled:
		status, reason = StatusCanceled, "cancelada pelo painel"
	case ctx.Err() != nil:
		status, reason = StatusStopped, "o laboratório foi encerrado durante a execução"
	case err != nil:
		status, reason = StatusFailed, err.Error()
	}
	if err := e.Finish(status, reason, end); err != nil {
		fmt.Fprintln(log, err)
		return
	}
	fmt.Fprintf(log, "\n==> %s %s (%s)\n", end.Format("15:04:05"), e.Status, e.Duration())
	if e.Error != "" {
		fmt.Fprintln(log, e.Error)
	}
	if err := l.Save(e); err != nil {
		fmt.Fprintln(log, err)
		return
	}
	// Not when the lab is shutting down: the series would queue an attempt that only runs
	// after the restart, out of the operator's sight.
	if ctx.Err() == nil {
		l.continueSeries(e, log)
	}
	if err := l.saveFinished(e); err != nil {
		fmt.Fprintln(log, err)
	}
}
