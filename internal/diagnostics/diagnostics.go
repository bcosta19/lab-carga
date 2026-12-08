// Package diagnostics verifies whether the lab host is ready to run load tests.
package diagnostics

import (
	"context"
	"fmt"
	"io"

	"github.com/bcosta19/lab-carga/internal/lab"
)

// Possible check statuses.
const (
	Ok      = "ok"
	Warning = "aviso"
	Failure = "falha"
)

// Check is the result of a single verification; a failure in a required check fails the report.
type Check struct {
	Name     string `json:"nome"`
	Status   string `json:"estado"`
	Required bool   `json:"obrigatorio"`
	Detail   string `json:"detalhe"`
	Hint     string `json:"dica,omitempty"`
}

// Report aggregates all checks; OK is false if any required check failed.
type Report struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"verificacoes"`
}

// Run executes all lab verification checks for l.
func Run(ctx context.Context, l *lab.Lab) Report {
	checks := []Check{
		checkDocker(ctx),
		checkCompose(ctx),
		checkBuildx(ctx),
		checkGit(ctx),
		checkCores(l.Config),
		checkMemory(),
		checkDisk(l.DataDir()),
		checkWritable(l.DataDir()),
		checkDataPath(ctx, l.Root),
		checkImage(ctx, l.Config.K6Image),
	}
	r := Report{OK: true, Checks: checks}
	for _, c := range checks {
		if c.Required && c.Status == Failure {
			r.OK = false
		}
	}
	return r
}

// Write prints the report to the terminal: ✓ ok, ! warning, ✗ failure, with a hint when there is an issue.
func Write(w io.Writer, r Report) {
	for _, c := range r.Checks {
		fmt.Fprintf(w, "%s %s: %s\n", symbol(c.Status), c.Name, c.Detail)
		if c.Hint != "" && c.Status != Ok {
			fmt.Fprintf(w, "    → %s\n", c.Hint)
		}
	}
	if r.OK {
		fmt.Fprintln(w, "\nlaboratório pronto para os testes")
		return
	}
	fmt.Fprintln(w, "\nexistem falhas obrigatórias: corrija antes de rodar os testes")
}

func symbol(status string) string {
	switch status {
	case Ok:
		return "✓"
	case Warning:
		return "!"
	default:
		return "✗"
	}
}
