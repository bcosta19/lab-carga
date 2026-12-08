package api

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/notify"
)

func (p *panel) listNotifications(w http.ResponseWriter, r *http.Request) {
	items, unread, err := p.notify.List(requestUser(r).ID, 30)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{"itens": items, "nao_lidas": unread})
}

// markNotificationsRead marks one notification ({"id": N}) or all of them ({}) as read.
func (p *panel) markNotificationsRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if err := p.notify.MarkRead(requestUser(r).ID, req.ID); err != nil {
		if errors.Is(err, notify.ErrNotFound) {
			respondError(w, http.StatusNotFound, err.Error())
			return
		}
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// notificationEvents sends "mudou" whenever the user's notifications change; the page refetches.
func (p *panel) notificationEvents(w http.ResponseWriter, r *http.Request) {
	changes, cancel := p.notify.Subscribe(requestUser(r).ID)
	defer cancel()
	sse := p.startSSE(w, r)
	if sse == nil {
		return
	}
	defer sse.close()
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
		case <-changes:
			if sse.send("mudou", "", []byte("{}")) != nil {
				return
			}
		}
	}
}

// notifyRunFinished tells whoever started the run how it ended.
func notifyRunFinished(n *notify.Service, e *lab.Run) {
	what := e.Project
	if e.Branch != "" {
		what += " (" + e.Branch + ")"
	}
	kind, title := notify.KindRunDone, "Teste concluído: "+what
	switch e.Status {
	case lab.StatusFailed:
		kind, title = notify.KindRunFailed, "Teste falhou: "+what
	case lab.StatusCanceled:
		kind, title = notify.KindRunCanceled, "Teste cancelado: "+what
	default:
		if e.Verdict != nil && e.Verdict.Title != "" {
			title = fmt.Sprintf("%s — %s", title, e.Verdict.Title)
		}
	}
	n.Send([]int64{e.UserID}, kind, title, "/execucoes/"+e.ID)
}
