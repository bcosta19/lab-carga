package lab

import (
	"fmt"
	"io"
	"strings"
)

// MaxRepeatAttempts bounds a series: each attempt is a whole test in the queue.
const MaxRepeatAttempts = 10

// RepeatSeries repeats the same test (same commit, parts and load) until a condition
// appears in a report, for problems that show up in some runs only (a login stuck for
// a minute in 1 of 5 runs). Each attempt is a run of its own in the history.
type RepeatSeries struct {
	First   string   `json:"primeira"`  // first run of the series
	Attempt int      `json:"tentativa"` // 1-based
	Max     int      `json:"maximo"`
	Until   StopRule `json:"ate"`
	// Reproduced: this attempt met the condition and ended the series; Reason says how.
	Reproduced bool   `json:"reproduziu,omitempty"`
	Reason     string `json:"motivo,omitempty"`
	Next       string `json:"proxima,omitempty"`
}

// StopRule: what counts as reproduced. Any rule that is set is enough.
type StopRule struct {
	MaxMs  float64 `json:"max_ms,omitempty"`     // some request took at least this long
	Fatal  bool    `json:"erro_fatal,omitempty"` // PHP fatal error or process killed mid-request
	Errors bool    `json:"erros,omitempty"`      // any HTTP error
	Stuck  bool    `json:"presos,omitempty"`     // stack of a slow request or process stuck
}

func (s StopRule) Empty() bool { return s.MaxMs <= 0 && !s.Fatal && !s.Errors && !s.Stuck }

// Describe is the condition in the user's words.
func (s StopRule) Describe() string {
	var parts []string
	if s.MaxMs > 0 {
		parts = append(parts, "algum acesso de "+fmtMs(s.MaxMs)+" ou mais")
	}
	if s.Fatal {
		parts = append(parts, "erro fatal do PHP")
	}
	if s.Errors {
		parts = append(parts, "algum erro HTTP")
	}
	if s.Stuck {
		parts = append(parts, "requisição ou processo PHP preso")
	}
	return strings.Join(parts, " ou ")
}

// Met reports whether the report shows the condition, and where.
func (s StopRule) Met(r *Report) (bool, string) {
	for _, c := range r.Scenarios {
		for _, n := range c.Levels {
			at := fmt.Sprintf("%s com %s", c.Name, plural(n.VUs, "usuário", "usuários"))
			if r.Profile == ProfileArrivals {
				at = fmt.Sprintf("%s com %d pessoas/min", c.Name, n.VUs)
			}
			maxMs := max(n.FullMax, n.Max)
			switch {
			case s.MaxMs > 0 && maxMs >= s.MaxMs:
				return true, fmt.Sprintf("%s: acesso de %s (rodada inteira)", at, fmtMs(maxMs))
			case s.Fatal && n.PHP != nil && len(n.PHP.Fatal) > 0:
				return true, fmt.Sprintf("%s: %s", at, n.PHP.Fatal[0].Name)
			case s.Fatal && n.PHP != nil && len(n.PHP.Killed) > 0:
				return true, fmt.Sprintf("%s: %s", at, n.PHP.Killed[0].Name)
			case s.Errors && n.ErrorsPct > 0:
				return true, fmt.Sprintf("%s: %s de erros", at, fmtPct(n.ErrorsPct))
			case s.Stuck && n.PHP != nil && len(n.PHP.Slow) > 0:
				return true, fmt.Sprintf("%s: %s parada por até %s", at, n.PHP.Slow[0].Request, fmtSeconds(n.PHP.Slow[0].MaxSec))
			case s.Stuck && n.Stuck != nil:
				return true, fmt.Sprintf("%s: %s preso por até %s", at, plural(n.Stuck.Processes, "processo PHP", "processos PHP"), fmtSeconds(n.Stuck.MaxSec))
			}
		}
	}
	return false, ""
}

// continueSeries decides, after an attempt finished, whether the series ends or queues
// the next attempt with the same commit and parameters.
func (l *Lab) continueSeries(e *Run, log io.Writer) {
	s := e.Repeat
	if s == nil {
		return
	}
	defer func() {
		if err := l.Save(e); err != nil {
			fmt.Fprintf(log, "Repetição até reproduzir: não foi possível salvar o andamento: %v\n", err)
		}
	}()
	if e.Status != StatusDone {
		s.Reason = fmt.Sprintf("Série encerrada: teste terminou como %s.", e.Status)
		fmt.Fprintf(log, "Repetição até reproduzir: série encerrada na tentativa %d de %d (o teste terminou como %s).\n", s.Attempt, s.Max, e.Status)
		return
	}
	rep, err := l.ReadReport(e.ID)
	if err != nil {
		s.Reason = "Série encerrada: sem relatório para conferir a condição."
		fmt.Fprintf(log, "Repetição até reproduzir: série encerrada, sem relatório para conferir a condição: %v\n", err)
		return
	}
	if ok, why := s.Until.Met(rep); ok {
		s.Reproduced, s.Reason = true, why
		fmt.Fprintf(log, "Repetição até reproduzir: condição atingida na tentativa %d de %d (%s).\n", s.Attempt, s.Max, why)
		return
	}
	if s.Attempt >= s.Max {
		s.Reason = fmt.Sprintf("Condição não observada em %d tentativas.", s.Max)
		fmt.Fprintf(log, "Repetição até reproduzir: a condição (%s) não apareceu em %d tentativas.\n", s.Until.Describe(), s.Max)
		return
	}
	u, err := l.LoadUpload(e.Upload)
	var next *Run
	if err == nil {
		next, err = l.NewRun(u, e.Params, e.Requester, e.UserID)
	}
	if err != nil {
		s.Reason = "Não foi possível criar a próxima tentativa."
		fmt.Fprintf(log, "Repetição até reproduzir: não foi possível enfileirar a tentativa %d: %v\n", s.Attempt+1, err)
		return
	}
	next.Branch, next.Commit = e.Branch, e.Commit
	next.Repeat = &RepeatSeries{First: s.First, Attempt: s.Attempt + 1, Max: s.Max, Until: s.Until}
	if err := l.Save(next); err != nil {
		s.Reason = "Não foi possível salvar a próxima tentativa."
		fmt.Fprintf(log, "Repetição até reproduzir: %v\n", err)
		return
	}
	l.Enqueue(next.ID)
	s.Next = next.ID
	s.Reason = "Condição não observada nesta tentativa; próxima na fila."
	fmt.Fprintf(log, "Repetição até reproduzir: condição não apareceu; tentativa %d de %d na fila (%s).\n", s.Attempt+1, s.Max, next.ID)
}
