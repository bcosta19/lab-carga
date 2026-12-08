package api

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/migration"
)

// Export and import of the whole lab state (administrator routes).

// Exports wait for in-flight API writers and hold them until the bundle is sent.
// Confirmation then rejects mutations until restart. Live streams never write.
func (p *panel) migrationBarrier(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		readOnly := r.Method == http.MethodGet || r.Method == http.MethodHead
		if r.URL.Path == "/api/saude" || r.URL.Path == "/api/aovivo" || strings.HasSuffix(r.URL.Path, "/eventos") || strings.HasPrefix(r.URL.Path, "/api/interno/") {
			next.ServeHTTP(w, r)
			return
		}
		exclusive := (r.Method == http.MethodPost && r.URL.Path == "/api/servidor/estado/aplicar") || (readOnly && r.URL.Path == "/api/servidor/estado/exportar")
		if exclusive {
			p.stateMu.Lock()
			defer p.stateMu.Unlock()
		} else {
			p.stateMu.RLock()
			defer p.stateMu.RUnlock()
		}
		if p.importConfirmed && (!readOnly || exclusive) {
			respondError(w, http.StatusServiceUnavailable, "importação confirmada: aguarde o reinício do painel")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (p *panel) stateStatus(w http.ResponseWriter, r *http.Request) {
	pending, err := migration.PendingImport(p.lab.Root)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	last, err := migration.LastOutcome(p.lab.Root)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, current := p.lab.DrainState()
	respondJSON(w, http.StatusOK, map[string]any{
		"tamanhos":   migration.Sizes(p.lab.Root),
		"pendente":   pending,
		"ultima":     last,
		"executando": current != "",
		"na_fila":    len(p.lab.LiveState().Queue),
	})
}

var unsafeFileChars = regexp.MustCompile(`[^a-zA-Z0-9.-]+`)

// download sets the attachment headers only on the first write, so errors before
// any byte (database snapshot) still get a JSON answer.
type download struct {
	w       http.ResponseWriter
	name    string
	started bool
}

func (d *download) Write(b []byte) (int, error) {
	if !d.started {
		d.started = true
		h := d.w.Header()
		h.Set("Content-Type", "application/gzip")
		h.Set("Content-Disposition", `attachment; filename="`+d.name+`"`)
		h.Set("Cache-Control", "no-store")
		d.w.WriteHeader(http.StatusOK)
	}
	return d.w.Write(b)
}

func (p *panel) exportState(w http.ResponseWriter, r *http.Request) {
	// Repository sync spans files and database writes. Wait for that whole
	// operation before freezing the queue, then keep it paused until export ends.
	resumeSync := p.lab.PauseSync()
	defer resumeSync()
	release, err := p.lab.FreezeForState()
	if err != nil {
		respondError(w, http.StatusConflict, err.Error())
		return
	}
	defer release()
	include := r.URL.Query().Get("incluir_testes")
	opts := migration.ExportOptions{IncludeTests: include != "0" && include != "false"}
	host, _ := os.Hostname()
	host = unsafeFileChars.ReplaceAllString(host, "-")
	if host == "" {
		host = "lab"
	}
	d := &download{w: w, name: "lab-carga-estado-" + host + "-" + time.Now().Format("2006-01-02") + ".tar.gz"}
	if err := migration.Export(r.Context(), p.lab.Root, p.lab.DB.DB, d, opts); err != nil {
		if !d.started {
			respondError(w, http.StatusInternalServerError, "exportar: "+err.Error())
			return
		}
		// Headers already sent: abort the connection so the browser reports a failed download.
		log.Printf("exportar estado: %v", err)
		panic(http.ErrAbortHandler)
	}
}

// importState receives the bundle as the raw body or as a file in multipart/form-data
// and streams it to disk; nothing in use changes until it is applied.
func (p *panel) importState(w http.ResponseWriter, r *http.Request) {
	var body io.Reader = r.Body
	if mr, err := r.MultipartReader(); err == nil {
		for {
			part, err := mr.NextPart()
			if err != nil {
				respondError(w, http.StatusBadRequest, "envie o arquivo .tar.gz exportado pelo lab-carga")
				return
			}
			if part.FileName() != "" {
				body = part
				break
			}
		}
	}
	pending, err := migration.StageWithNetworkRepos(r.Context(), p.lab.Root, body)
	switch {
	case err == nil:
		respondJSON(w, http.StatusCreated, pending)
	case errors.Is(err, migration.ErrBusy):
		respondError(w, http.StatusConflict, err.Error())
	case errors.Is(err, migration.ErrInvalid):
		respondError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		respondError(w, http.StatusInternalServerError, err.Error())
	}
}

func (p *panel) cancelImport(w http.ResponseWriter, r *http.Request) {
	if err := migration.CancelPending(p.lab.Root); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, migration.ErrBusy) {
			status = http.StatusConflict
		}
		respondError(w, status, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// applyImport confirms the staged import and restarts the panel, which swaps the
// data before opening the database. It refuses while a test runs or waits in the
// queue; the queue stays drained until the restart.
func (p *panel) applyImport(w http.ResponseWriter, r *http.Request) {
	pending, err := migration.PendingImport(p.lab.Root)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if pending == nil {
		respondError(w, http.StatusConflict, "nenhuma importação preparada: envie o arquivo exportado antes")
		return
	}
	if p.restart == nil {
		respondError(w, http.StatusInternalServerError, "reinício indisponível")
		return
	}
	if p.updates != nil && p.updates.Busy() {
		respondError(w, http.StatusConflict, "há uma atualização do laboratório agendada ou em andamento: espere ou cancele antes de aplicar a importação")
		return
	}
	release, err := p.lab.FreezeForState()
	if err != nil {
		respondError(w, http.StatusConflict, err.Error())
		return
	}
	if err := migration.Confirm(p.lab.Root); err != nil {
		release()
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	p.importConfirmed = true
	log.Printf("importação confirmada por %s: reiniciando o painel", requestUser(r).Login)
	respondJSON(w, http.StatusAccepted, map[string]string{
		"mensagem": "Importação confirmada. O painel reinicia sozinho em alguns segundos e passa a usar os dados importados: entre de novo com um usuário da máquina de origem. Se ele não voltar, inicie o lab-carga de novo nesta máquina; a importação é aplicada na partida.",
	})
	go func() {
		time.Sleep(time.Second)
		p.restart()
	}()
}
