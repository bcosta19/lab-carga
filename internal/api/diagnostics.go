package api

import (
	"net/http"

	"github.com/bcosta19/lab-carga/internal/diagnostics"
)

// diagnostics responds with the environment check report (GET /api/diagnostico).
func (p *panel) diagnostics(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, diagnostics.Run(r.Context(), p.lab))
}
