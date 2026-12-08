package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bcosta19/lab-carga/internal/update"
)

// Updating the lab from the panel, from a published release (maintainers).

// maxReleaseNotes bounds the release notes sent to the page.
const maxReleaseNotes = 20000

type updateTest struct {
	ID        string `json:"id"`
	Project   string `json:"projeto"`
	Requester string `json:"solicitante"`
	Position  int    `json:"posicao,omitempty"`
}

// releaseNotes turns the GitHub release body into the blocks the page renders as text.
func releaseNotes(body string) []changelogBlock {
	if len(body) > maxReleaseNotes {
		body = body[:maxReleaseNotes]
	}
	entries := parseChangelog("## [notas]\n" + body)
	if len(entries) == 0 {
		return []changelogBlock{}
	}
	blocks := append([]changelogBlock{}, entries[0].Blocks...)
	for _, section := range entries[0].Sections {
		blocks = append(blocks, changelogBlock{Type: "paragrafo", Text: section.Title + ":"})
		blocks = append(blocks, section.Blocks...)
	}
	return blocks
}

func (p *panel) updateAvailable(w http.ResponseWriter, r *http.Request) bool {
	if !maintainerOnly(w, r) {
		return false
	}
	if p.updates == nil {
		respondError(w, http.StatusServiceUnavailable, "atualização pelo painel indisponível")
		return false
	}
	return true
}

func updateError(w http.ResponseWriter, err error) {
	var e *update.Error
	if errors.As(err, &e) {
		respondError(w, e.Status, e.Msg)
		return
	}
	respondError(w, http.StatusInternalServerError, err.Error())
}

func (p *panel) updateStatus(w http.ResponseWriter, r *http.Request) {
	if !p.updateAvailable(w, r) {
		return
	}
	st := p.updates.Status(r.Context(), r.URL.Query().Get("verificar") == "1")
	notes := []changelogBlock{}
	if st.Latest != nil {
		notes = releaseNotes(p.updates.Notes())
	}
	draining, _ := p.lab.DrainState()
	state := p.lab.LiveState()
	var current *updateTest
	if state.Current != nil && state.Current.Run != nil {
		run := state.Current.Run
		current = &updateTest{ID: run.ID, Project: run.Project, Requester: run.Requester}
	}
	queue := []updateTest{}
	for _, item := range state.Queue {
		queue = append(queue, updateTest{ID: item.Run.ID, Project: item.Run.Project, Requester: item.Run.Requester, Position: item.Position})
	}
	respondJSON(w, http.StatusOK, struct {
		update.Status
		Notes    []changelogBlock `json:"notas"`
		Running  *updateTest      `json:"executando"`
		Queue    []updateTest     `json:"fila"`
		Draining bool             `json:"drenando"`
	}{st, notes, current, queue, draining})
}

type updateRequest struct {
	Tag  string `json:"tag"`
	When string `json:"quando"`
}

func (p *panel) updatePrepare(w http.ResponseWriter, r *http.Request) {
	if !p.updateAvailable(w, r) {
		return
	}
	var req updateRequest
	if !readBody(w, r, &req) {
		return
	}
	if err := p.updates.Prepare(r.Context(), strings.TrimSpace(req.Tag)); err != nil {
		updateError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"mensagem": "Versão " + req.Tag + " baixada e conferida. Falta escolher quando atualizar."})
}

func (p *panel) updateApply(w http.ResponseWriter, r *http.Request) {
	if !p.updateAvailable(w, r) {
		return
	}
	var req updateRequest
	if !readBody(w, r, &req) {
		return
	}
	tag := strings.TrimSpace(req.Tag)
	if err := p.updates.Apply(r.Context(), tag, req.When, requestUser(r).Login); err != nil {
		updateError(w, err)
		return
	}
	msg := "Atualização para " + tag + " instalada. O painel reinicia sozinho em alguns segundos; os testes na fila continuam depois do reinício."
	if req.When == update.ApplyAfterTest {
		msg = "Atualização para " + tag + " agendada: nenhum teste novo começa e o painel atualiza quando o teste atual terminar. Os testes na fila continuam depois do reinício."
	}
	respondJSON(w, http.StatusAccepted, map[string]string{"mensagem": msg})
}

func (p *panel) updateCancel(w http.ResponseWriter, r *http.Request) {
	if !p.updateAvailable(w, r) {
		return
	}
	if err := p.updates.Cancel(); err != nil {
		updateError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
