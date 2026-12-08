package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/bcosta19/lab-carga/internal/feedback"
)

func reportError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, feedback.ErrInvalid):
		respondError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, feedback.ErrNotFound):
		respondError(w, http.StatusNotFound, err.Error())
	default:
		respondError(w, http.StatusInternalServerError, err.Error())
	}
}

func (p *panel) reportOptions(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, map[string]any{
		"tipos":              feedback.Kinds,
		"etiquetas":          feedback.Tags,
		"github_configurado": p.feedback.Configured(),
		"max_anexos":         feedback.MaxAttachments,
		"max_anexo_mb":       feedback.MaxAttachmentBytes >> 20,
	})
}

// listReports: each user sees their own reports; maintainers see all of them.
func (p *panel) listReports(w http.ResponseWriter, r *http.Request) {
	u := requestUser(r)
	list, err := p.feedback.List(u.ID, u.Maintainer)
	if err != nil {
		reportError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, list)
}

func (p *panel) createReport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, feedback.MaxAttachments*feedback.MaxAttachmentBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		respondError(w, http.StatusBadRequest, "envie o relato como multipart/form-data")
		return
	}
	fields := map[string]string{}
	var tags []string
	var files []feedback.Attachment
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			respondError(w, http.StatusBadRequest, "pedido inválido: "+err.Error())
			return
		}
		if part.FormName() == "anexos" {
			if len(files) == feedback.MaxAttachments {
				respondError(w, http.StatusUnprocessableEntity, "anexe no máximo 5 imagens")
				return
			}
			data, err := io.ReadAll(io.LimitReader(part, feedback.MaxAttachmentBytes+1))
			if err != nil {
				respondError(w, http.StatusBadRequest, "pedido inválido: "+err.Error())
				return
			}
			files = append(files, feedback.Attachment{Data: data})
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, 64<<10))
		if err != nil {
			respondError(w, http.StatusBadRequest, "pedido inválido: "+err.Error())
			return
		}
		if part.FormName() == "etiquetas" {
			tags = append(tags, string(value))
		} else {
			fields[part.FormName()] = string(value)
		}
	}
	u := requestUser(r)
	report, err := p.feedback.Create(u.ID, u.Name+" ("+u.Login+")", fields["tipo"], fields["titulo"], fields["descricao"], tags, files)
	if err != nil {
		reportError(w, err)
		return
	}
	respondJSON(w, http.StatusCreated, report)
}

func (p *panel) reportAttachment(w http.ResponseWriter, r *http.Request) {
	id, ok := routeID(w, r)
	if !ok {
		return
	}
	report, err := p.feedback.Get(id)
	u := requestUser(r)
	if err == nil && report.UserID != u.ID && !u.Maintainer {
		err = feedback.ErrNotFound
	}
	if err != nil {
		reportError(w, err)
		return
	}
	file := p.feedback.AttachmentPath(report, r.PathValue("nome"))
	if file == "" || strings.Contains(r.PathValue("nome"), "/") {
		respondError(w, http.StatusNotFound, "anexo não encontrado")
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, file)
}

// maintainerOnly answers 403 and returns false for users who are not maintainers.
func maintainerOnly(w http.ResponseWriter, r *http.Request) bool {
	if !requestUser(r).Maintainer {
		respondError(w, http.StatusForbidden, "acesso restrito a mantenedores")
		return false
	}
	return true
}

func (p *panel) retryReport(w http.ResponseWriter, r *http.Request) {
	if !maintainerOnly(w, r) {
		return
	}
	id, ok := routeID(w, r)
	if !ok {
		return
	}
	if err := p.feedback.Retry(id); err != nil {
		reportError(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (p *panel) githubStatus(w http.ResponseWriter, r *http.Request) {
	if !maintainerOnly(w, r) {
		return
	}
	c, err := p.feedback.Status()
	if err != nil {
		reportError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, c)
}

func (p *panel) githubConnect(w http.ResponseWriter, r *http.Request) {
	if !maintainerOnly(w, r) {
		return
	}
	var req struct {
		ClientID string `json:"client_id"`
		Repo     string `json:"repositorio"`
	}
	if !readBody(w, r, &req) {
		return
	}
	code, err := p.feedback.StartConnect(r.Context(), requestUser(r).ID, req.ClientID, req.Repo)
	if err != nil {
		connectError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, code)
}

func (p *panel) githubConnectPoll(w http.ResponseWriter, r *http.Request) {
	if !maintainerOnly(w, r) {
		return
	}
	status, err := p.feedback.PollConnect(r.Context())
	if err != nil {
		connectError(w, err)
		return
	}
	respondJSON(w, http.StatusOK, map[string]string{"situacao": status})
}

func (p *panel) githubDisconnect(w http.ResponseWriter, r *http.Request) {
	if !maintainerOnly(w, r) {
		return
	}
	if err := p.feedback.Disconnect(); err != nil {
		reportError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// connectError: failures come from GitHub or from the maintainer's setup, not from the panel.
func connectError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, feedback.ErrInvalid):
		respondError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, feedback.ErrNoConnect):
		respondError(w, http.StatusGone, err.Error())
	default:
		respondError(w, http.StatusBadGateway, err.Error())
	}
}
