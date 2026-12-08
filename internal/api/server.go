package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/version"
)

// Server status for admins: what used to need SSH (version, queue, backups, Docker, integrations).

type backupRow struct {
	File   string `json:"arquivo"`
	Size   int64  `json:"tamanho"`
	Reason string `json:"motivo"`
	OK     bool   `json:"ok"`
	Error  string `json:"erro"`
	DoneAt string `json:"feito_em"`
}

// dockerUsage is one line of `docker system df`.
type dockerUsage struct {
	Type        string `json:"tipo"`
	Total       string `json:"total"`
	Active      string `json:"ativos"`
	Size        string `json:"tamanho"`
	Reclaimable string `json:"recuperavel"`
}

func (p *panel) serverStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	draining, current := p.lab.DrainState()
	state := p.lab.LiveState()

	backups := []backupRow{}
	if rows, err := p.lab.DB.DB.QueryContext(ctx, "SELECT arquivo, tamanho, motivo, ok, erro, feito_em FROM backups ORDER BY feito_em DESC, id DESC LIMIT 30"); err == nil {
		for rows.Next() {
			var b backupRow
			if rows.Scan(&b.File, &b.Size, &b.Reason, &b.OK, &b.Error, &b.DoneAt) == nil {
				backups = append(backups, b)
			}
		}
		rows.Close()
	}

	var pendingUsers, waitingReports, failedReports int
	db := p.lab.DB.DB
	db.QueryRowContext(ctx, "SELECT count(*) FROM usuarios WHERE pendente=1").Scan(&pendingUsers)
	db.QueryRowContext(ctx, "SELECT count(*) FROM relatos WHERE enviado_em IS NULL AND erro=''").Scan(&waitingReports)
	db.QueryRowContext(ctx, "SELECT count(*) FROM relatos WHERE enviado_em IS NULL AND erro<>''").Scan(&failedReports)

	var github any
	if p.feedback != nil {
		if c, err := p.feedback.Status(); err == nil {
			github = c
		}
	}
	var running any
	if current != "" {
		running = current
	}
	docker := []dockerUsage{}
	if !p.lab.Demo {
		docker = dockerDiskUsage(ctx)
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"versao":             version.Version,
		"commit":             version.Commit,
		"compilado_em":       version.Date,
		"iniciado_em":        p.startedAt.UTC().Format(time.RFC3339),
		"raiz":               p.lab.Root,
		"drenando":           draining,
		"executando":         running,
		"na_fila":            len(state.Queue),
		"backup":             map[string]any{"config": p.lab.Config.Backup, "copias": backups},
		"usuarios_pendentes": pendingUsers,
		"relatos":            map[string]int{"aguardando": waitingReports, "com_erro": failedReports},
		"github":             github,
		"docker":             docker,
	})
}

// dockerDiskUsage runs `docker system df`; empty when Docker does not answer.
func dockerDiskUsage(ctx context.Context) []dockerUsage {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "system", "df", "--format", "{{json .}}").Output()
	usage := []dockerUsage{}
	if err != nil {
		return usage
	}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		var line struct {
			Type, TotalCount, Active, Size, Reclaimable string
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil {
			usage = append(usage, dockerUsage{line.Type, line.TotalCount, line.Active, line.Size, line.Reclaimable})
		}
	}
	return usage
}

// manualBackup makes a backup now, as `lab-carga backup` does over SSH.
func (p *panel) manualBackup(w http.ResponseWriter, r *http.Request) {
	file, err := backup.CreateManual(r.Context(), p.lab.DB.DB, p.lab.Root, p.lab.Config.Backup, "")
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, map[string]string{"arquivo": file})
}
