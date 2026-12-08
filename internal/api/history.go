package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/bcosta19/lab-carga/internal/lab"
)

func (p *panel) projectConditions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := p.lab.LoadProject(id); err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	conditions, err := p.lab.ListConditions(id)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if conditions == nil {
		conditions = []lab.ConditionHistory{}
	}
	respondJSON(w, http.StatusOK, map[string]any{"condicoes": conditions})
}

func (p *panel) projectHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := p.lab.LoadProject(id); err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	condition := r.URL.Query().Get("condicao")
	if condition == "" {
		respondError(w, http.StatusBadRequest, "informe a condição")
		return
	}
	runs, err := p.lab.ConditionHistory(id, condition)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	baseline, err := p.lab.ConditionBaseline(id, condition)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type item struct {
		Run struct {
			runJSON
			Message string `json:"mensagem"`
		} `json:"execucao"`
		Report   *lab.Report    `json:"relatorio"`
		Capacity map[string]int `json:"capacidade"`
	}
	items := make([]item, 0, len(runs))
	for _, e := range runs {
		rep, err := p.lab.ReadReport(e.ID)
		if err != nil {
			respondError(w, http.StatusInternalServerError, "erro ao carregar relatório: "+err.Error())
			return
		}
		capacities := make(map[string]int, len(rep.Scenarios))
		for _, c := range rep.Scenarios {
			if c != nil {
				capacities[c.Name] = c.Capacity
			}
		}
		var it item
		it.Run.runJSON = toJSON(e)
		if u, err := p.lab.LoadUpload(e.Upload); err == nil {
			it.Run.Message = u.Message
		}
		it.Report, it.Capacity = rep, capacities
		items = append(items, it)
	}
	respondJSON(w, http.StatusOK, map[string]any{"execucoes": items, "referencia": baseline})
}

func (p *panel) setBaseline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := p.lab.LoadProject(id); err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	var req struct {
		Run string `json:"execucao"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if req.Run == "" || r.PathValue("condicao") == "" {
		respondError(w, http.StatusBadRequest, "informe a execução e a condição")
		return
	}
	err := p.lab.SetBaseline(id, r.PathValue("condicao"), req.Run, requestUser(r).ID)
	if errors.Is(err, os.ErrNotExist) {
		respondError(w, http.StatusNotFound, "execução concluída desta condição não encontrada")
		return
	}
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) removeBaseline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := p.lab.LoadProject(id); err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	if err := p.lab.RemoveBaseline(id, r.PathValue("condicao")); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) repeatRun(w http.ResponseWriter, r *http.Request) {
	base, err := p.lab.LoadRun(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "teste não encontrado")
		return
	}
	var req struct {
		Ref         string `json:"ref"`
		Repetitions *int   `json:"repeticoes"`
		// Until: repeat one attempt at a time until the condition shows up, up to
		// "repeticoes" attempts (series), instead of queueing them all at once.
		Until *lab.StopRule `json:"ate"`
	}
	if !readBody(w, r, &req) {
		return
	}
	ref := strings.TrimSpace(req.Ref)
	n := 1
	if req.Repetitions != nil {
		n = *req.Repetitions
	}
	series := req.Until != nil
	if series && req.Until.Empty() {
		respondError(w, http.StatusBadRequest, "informe a condição de parada: tempo máximo, erro fatal, erros HTTP ou processo preso")
		return
	}
	limit := 3
	if series {
		limit = lab.MaxRepeatAttempts
	}
	if ref == "" || n < 1 || n > limit {
		respondError(w, http.StatusBadRequest, fmt.Sprintf("informe a referência e de 1 a %d repetições", limit))
		return
	}
	if series {
		n = 1 // the next attempts are queued as each one ends without the condition
	}
	project, err := p.lab.RunProjectID(base.ID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if project == "" {
		respondError(w, http.StatusUnprocessableEntity, "execução sem projeto de repositório")
		return
	}
	u := requestUser(r)
	upload, err := p.lab.CreateRefUpload(r.Context(), project, ref, u.Name)
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	par := lab.AdjustToUpload(base.Params, upload)
	runs := make([]runJSON, 0, n)
	for range n {
		e, err := p.lab.NewRun(upload, par, u.Name, u.ID)
		if err != nil {
			respondError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if series {
			attempts := lab.MaxRepeatAttempts
			if req.Repetitions != nil {
				attempts = *req.Repetitions
			}
			e.Repeat = &lab.RepeatSeries{First: e.ID, Attempt: 1, Max: attempts, Until: *req.Until}
			if err := p.lab.Save(e); err != nil {
				respondError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		p.lab.Enqueue(e.ID)
		runs = append(runs, toJSON(e))
	}
	respondJSON(w, http.StatusCreated, map[string]any{"execucoes": runs})
}
