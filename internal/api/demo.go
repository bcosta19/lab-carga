package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/diagnostics"
	"github.com/bcosta19/lab-carga/internal/feedback"
	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/system"
	"github.com/bcosta19/lab-carga/internal/version"
)

// These credentials exist only in the disposable, loopback-only demonstration.
const demoPassword = "demonstracao-local-2026"

type demoPersona struct {
	Login       string `json:"login"`
	Name        string `json:"nome"`
	Description string `json:"descricao"`
}

var demoPersonas = []demoPersona{
	{"ana", "Ana", "Dona do projeto"},
	{"bruno", "Bruno", "Membro do projeto"},
	{"carla", "Carla", "Desenvolvedora visitante"},
	{"diego", "Diego", "Administrador"},
	{"elisa", "Elisa", "Mantenedora"},
}

// SeedDemo populates only a Lab explicitly opened as a disposable demo by the CLI.
func SeedDemo(l *lab.Lab) error {
	if !l.Demo {
		return errors.New("a demonstração exige um laboratório descartável")
	}
	s := auth.New(l.DB.DB)
	ids := make([]int64, len(demoPersonas))
	for i, persona := range demoPersonas {
		role := "dev"
		if persona.Login == "diego" {
			role = "admin"
		}
		u, err := s.CreateUser(persona.Login, persona.Name, demoPassword, role)
		if err != nil {
			return err
		}
		ids[i] = u.ID
		if persona.Login == "elisa" {
			if err := s.SetMaintainer(u.ID, true); err != nil {
				return err
			}
		}
	}
	if err := s.RequestAccess("fabio", "Fábio · pedido de exemplo", demoPassword); err != nil {
		return err
	}
	reports := feedback.New(l.DB.DB, filepath.Join(l.DataDir(), "relatos"), nil)
	if _, err := reports.Create(ids[1], "Bruno", "melhoria", "Comparar o checkout antes e depois do índice", "Relato de demonstração: a comparação ajuda a equipe a investigar o gargalo. Nenhuma issue será enviada ao GitHub.", []string{"relatorios"}, nil); err != nil {
		return err
	}
	return l.SeedDemo(ids[0], ids[1])
}

func (p *panel) demoStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if p.lab == nil || !p.lab.Demo {
		respondJSON(w, http.StatusOK, map[string]any{"ativo": false})
		return
	}
	respondJSON(w, http.StatusOK, map[string]any{
		"ativo": true, "perfis": demoPersonas, "projeto": "demo-store",
		"referencia": "demo-baseline", "recente": "demo-current",
	})
}

func (p *panel) demoSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login string `json:"login"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if !slices.ContainsFunc(demoPersonas, func(persona demoPersona) bool { return persona.Login == req.Login }) {
		respondError(w, http.StatusBadRequest, "escolha um dos perfis de demonstração")
		return
	}
	p.demoLogin(w, r, req.Login)
}

func (p *panel) demoLogin(w http.ResponseWriter, r *http.Request, login string) {
	token, u, err := p.auth.Login(login, demoPassword, clientIP(r), r.UserAgent())
	if err != nil {
		authError(w, err)
		return
	}
	if previous := sessionToken(r); previous != "" {
		if err := p.auth.Logout(previous); err != nil {
			respondError(w, http.StatusInternalServerError, "não foi possível trocar o perfil de demonstração")
			return
		}
	}
	setSessionCookie(w, r, token)
	respondJSON(w, http.StatusOK, map[string]any{"usuario": u, "configurar": false})
}

// Reject operations that could leave the simulation (including environment credentials).
// Real permissions still run first; ordinary local edits use the disposable database.
func (p *panel) demoBarrier(next http.Handler) http.Handler {
	if p.lab == nil || !p.lab.Demo {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if r.Method == http.MethodGet {
			switch path {
			case "/api/aovivo":
				p.demoLive(w, r)
				return
			case "/api/interno/aovivo":
				if !p.internalAuthorized(r) {
					respondError(w, http.StatusUnauthorized, "credencial interna necessária")
					return
				}
				p.demoLive(w, r)
				return
			case "/api/diagnostico":
				respondJSON(w, http.StatusOK, diagnostics.Report{OK: true, Checks: []diagnostics.Check{{Name: "Demonstração", Status: diagnostics.Warning, Detail: "Ambiente simulado: Docker, Git e k6 não são executados; isto não verifica a máquina."}}})
				return
			case "/api/servidor/atualizacao":
				if !maintainerOnly(w, r) {
					return
				}
				respondJSON(w, http.StatusOK, map[string]any{
					"versao": version.Version, "suporte": map[string]any{"ok": false, "motivo": "Demonstração: atualizações e conexões externas estão desativadas."},
					"ultima": nil, "disponivel": false, "preparada": false, "preparando": false, "agendada": nil,
					"aplicando": false, "importacao_pendente": false, "ultima_atualizacao": nil,
					"notas": []changelogBlock{}, "executando": nil, "fila": []updateTest{}, "drenando": false,
				})
				return
			}
		}
		mutation := r.Method != http.MethodGet && r.Method != http.MethodHead
		blocked := mutation && (strings.HasPrefix(path, "/api/github") || strings.HasPrefix(path, "/api/servidor/atualizacao") || strings.HasPrefix(path, "/api/servidor/estado") || strings.HasSuffix(path, "/reenviar") || strings.HasPrefix(path, "/gancho/"))
		if blocked || (r.Method == http.MethodPost && (path == "/api/projetos" || path == "/api/envios")) {
			respondError(w, http.StatusForbidden, "Demonstração: use o projeto de exemplo. Conexões externas, novos repositórios, ZIPs, importações e atualizações estão desativados.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func demoSample(at time.Time, active bool) system.Sample {
	wave := 4 * math.Sin(float64(at.Unix())/3)
	cpu := 12 + wave
	if active {
		cpu = 65 + wave
	}
	cores := make([]system.Core, 8)
	for i := range cores {
		cores[i] = system.Core{ID: i, Percent: cpu + float64(i%3)}
	}
	containers := []system.Container{}
	k6 := system.K6{}
	if active {
		for i, name := range []string{"php", "nginx", "mysql", "redis"} {
			containers = append(containers, system.Container{ID: fmt.Sprintf("demo-%d", i), Name: "demo-" + name, Service: name, Origin: "compose", CPUPercent: cpu / float64(i+1), MemoryUsed: 256 << 20, MemoryLimit: 1 << 30, MemoryPercent: 25, CPULimit: 2})
		}
		k6 = system.K6{Active: true, Running: true, VUs: 50, MaxVUs: 100, ReqPerSec: 180 + wave, Requests: 2400, DurationMs: 240 + wave, DurationMetric: "p(95)", Iterations: 1200, IterationsPerSec: 90}
	}
	return system.Sample{
		At: at, CPU: system.CPU{Total: cpu, Cores: cores, System: system.Group{Cores: []int{0, 1}, Average: 8 + wave}, Target: system.Group{Cores: []int{2, 3, 4, 5}, Average: cpu}, Generator: system.Group{Cores: []int{6, 7}, Average: cpu / 2}},
		Memory:  system.Memory{Total: 16 << 30, Used: 6 << 30, Available: 10 << 30, Percent: 37.5},
		Disk:    system.Disk{Path: "/demo", Device: "simulado", Total: 256 << 30, Used: 64 << 30, Free: 192 << 30, Percent: 25, ReadBps: 1 << 20, WriteBps: 2 << 20},
		Network: system.Network{RxBps: 120000 + wave*1000, TxBps: 420000 + wave*1000}, Load: [3]float64{2.4, 1.8, 1.2}, UptimeSec: 7200,
		Containers: containers, K6: k6, Warnings: []string{"Demonstração: todas as métricas são simuladas."},
	}
}

func (p *panel) demoLive(w http.ResponseWriter, r *http.Request) {
	sse := p.startSSE(w, r)
	if sse == nil {
		return
	}
	defer sse.close()
	send := func(name string, v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return sse.send(name, "", data)
	}
	info := struct {
		system.Info
		Version string `json:"versao"`
	}{system.Info{Hostname: "laboratorio-demo", OS: "Linux (simulado)", Kernel: "demonstração", CPUModel: "CPU de exemplo", Cores: 8, TotalMemory: 16 << 30}, version.Version}
	if send("info", info) != nil {
		return
	}
	history := make([]system.Sample, 30)
	now := time.Now()
	for i := range history {
		history[i] = demoSample(now.Add(time.Duration(i-29)*time.Second), false)
	}
	if send("historico", history) != nil {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		state := p.lab.LiveState()
		if send("estado", state) != nil || send("amostra", demoSample(time.Now(), state.Current != nil)) != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-p.done:
			return
		case <-sse.revalidation():
			if !sse.authorized() {
				return
			}
			continue
		case <-ticker.C:
		}
	}
}
