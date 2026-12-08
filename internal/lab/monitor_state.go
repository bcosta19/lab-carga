package lab

import "time"

// MonitorState gathers the current run and queue state for live consumers.
type MonitorState struct {
	Current *MonitorRun        `json:"atual"`
	Queue   []MonitorQueueItem `json:"fila"`
}

type MonitorRun struct {
	Run          *Run        `json:"execucao"`
	Bar          ProgressBar `json:"barra"`
	Progress     int         `json:"progresso"`
	StepIndex    int         `json:"etapa_indice"`
	StepTotal    int         `json:"etapa_total"`
	RemainingSec int         `json:"restante_s"`
}

type MonitorQueueItem struct {
	Run      *Run `json:"execucao"`
	Position int  `json:"posicao"`
}

// LiveState copies identifiers under the lock and reads run data outside the lock.
func (l *Lab) LiveState() MonitorState {
	l.mu.Lock()
	queue := append([]string(nil), l.queue...)
	current := ""
	if l.current != nil {
		current = l.current.id
	}
	l.mu.Unlock()

	state := MonitorState{Queue: []MonitorQueueItem{}}
	if current != "" {
		if e, err := l.LoadRun(current); err == nil {
			b := e.ProgressBar()
			done := b.Done
			if b.StartedAt != 0 {
				done += min(time.Since(time.UnixMilli(b.StartedAt)).Seconds(), b.Est*0.95)
			}
			a := &MonitorRun{Run: e, Bar: b, Progress: e.Progress(), StepTotal: len(e.Steps), RemainingSec: int(max(0, b.Total-done))}
			for i, step := range e.Steps {
				if step.Status == StepRunning {
					a.StepIndex = i + 1
					break
				}
			}
			state.Current = a
		}
	}
	for _, id := range queue {
		if e, err := l.LoadRun(id); err == nil {
			state.Queue = append(state.Queue, MonitorQueueItem{Run: e, Position: len(state.Queue) + 1})
		}
	}
	return state
}
