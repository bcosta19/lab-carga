package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bcosta19/lab-carga"
	"github.com/bcosta19/lab-carga/internal/auth"
	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/feedback"
	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/network"
	"github.com/bcosta19/lab-carga/internal/notify"
	"github.com/bcosta19/lab-carga/internal/system"
	"github.com/bcosta19/lab-carga/internal/update"
)

type panel struct {
	lab             *lab.Lab
	monitor         *system.Monitor
	auth            *auth.Service
	feedback        *feedback.Service
	notify          *notify.Service
	updates         *update.Service
	startedAt       time.Time
	internalToken   string
	done            <-chan struct{} // the panel is shutting down: closes live connections
	restart         func()          // shuts the panel down and makes ServePanel return ErrRestart
	stateMu         sync.RWMutex    // excludes state confirmation from in-flight mutations
	importConfirmed bool
}

// startupConfirmDelay is how long a freshly updated panel must keep serving before the
// update counts as successful; a start that dies earlier is rolled back.
const startupConfirmDelay = 5 * time.Second

// ErrRestart is returned by ServePanel when an import or an update asks for a restart:
// the caller re-executes the process, which applies the import (or runs the new binary)
// before opening the database.
var ErrRestart = errors.New("reinício solicitado")

// ServePanel starts the panel on address; with an active certificate, it speaks HTTPS.
// An empty sshAddress disables the terminal monitor over SSH. A non-nil startup confirms the
// update that just started once the panel has been serving for a few seconds.
func ServePanel(ctx context.Context, l *lab.Lab, address, sshAddress string, cert network.TLS, startup *update.Guard) error {
	ctx, stopPanel := context.WithCancel(ctx)
	defer stopPanel()
	var restartRequested atomic.Bool
	listener, token, cleanup, err := preparePanel(l.Root, address)
	if err != nil {
		return err
	}
	defer cleanup()
	queueDone := l.StartQueue(ctx)
	var syncDone <-chan struct{}
	if !l.Demo {
		syncDone = l.StartSync(ctx)
		backupCtx, stopBackup := context.WithCancel(ctx)
		backupDone := startBackup(backupCtx, l)
		defer func() { stopBackup(); <-backupDone }()
	}
	defer func() {
		stopPanel()
		<-queueDone
		if syncDone != nil {
			<-syncDone
		}
	}()
	var monitor *system.Monitor
	if !l.Demo {
		monitorCtx, stopMonitor := context.WithCancel(ctx)
		cfg := l.Config
		monitor = system.New(system.Config{
			DataDir:        filepath.Join(l.Root, "dados"),
			SystemCPUs:     system.RemainingCPUs(runtime.NumCPU(), cfg.TargetCPUs, cfg.GeneratorCPUs),
			TargetCPUs:     cfg.TargetCPUs,
			GeneratorCPUs:  cfg.GeneratorCPUs,
			ComposeProject: "lab", ContainerPrefix: "lab-k6-",
			K6Addr: fmt.Sprintf("127.0.0.1:%d", cfg.K6APIPort),
		})
		monitorDone := make(chan struct{})
		go func() { defer close(monitorDone); monitor.Start(monitorCtx) }()
		defer func() { stopMonitor(); <-monitorDone }()
	}
	authService := auth.New(l.DB.DB)
	setupToken, err := authService.SetupToken()
	if err != nil && !errors.Is(err, auth.ErrSetupClosed) {
		return err
	}
	scheme := "http"
	if cert.Enabled() {
		scheme = "https"
	}
	if setupToken != "" {
		host, port, err := net.SplitHostPort(listener.Addr().String())
		if err != nil {
			return err
		}
		if host == "" || host == "::" || host == "0.0.0.0" {
			host = "127.0.0.1"
		}
		log.Printf("primeiro acesso: %s://%s/configurar?token=%s", scheme, net.JoinHostPort(host, port), setupToken)
	}
	notifications := notify.New(l.DB.DB)
	l.OnRunFinished = func(e *lab.Run) { notifyRunFinished(notifications, e) }
	var github *feedback.GitHub
	if !l.Demo {
		github = feedback.GitHubFromEnv()
	}
	reports := feedback.New(l.DB.DB, filepath.Join(l.Root, "dados", "relatos"), github)
	if !l.Demo && !reports.Configured() {
		log.Print("relatos: conecte o GitHub na página Relatos (mantenedores) ou defina LAB_GITHUB_TOKEN e LAB_GITHUB_REPO")
	}
	reports.Notify = notifications
	reportsDone := make(chan struct{})
	if !l.Demo {
		go func() { defer close(reportsDone); reports.Run(ctx) }()
	} else {
		close(reportsDone)
	}
	defer func() { stopPanel(); <-reportsDone }()
	p := &panel{lab: l, monitor: monitor, done: ctx.Done(), internalToken: token, auth: authService, feedback: reports, notify: notifications, startedAt: time.Now()}
	p.restart = func() { restartRequested.Store(true); stopPanel() }
	if !l.Demo {
		exe, err := update.ExecutablePath()
		if err != nil {
			log.Printf("atualização pelo painel indisponível: %v", err)
		}
		p.updates = update.New(l.Root, exe)
		p.updates.Context = ctx
		p.updates.Queue = l
		p.updates.Notify = notifications
		p.updates.Restart = p.restart
		p.updates.GitHubToken = reports.TokenFor
		p.updates.Backup = func(ctx context.Context, name string) (string, error) {
			return backup.CreateManual(ctx, l.DB.DB, l.Root, l.Config.Backup, name)
		}
		p.updates.Schema = func(ctx context.Context) (int, error) { return update.SchemaVersion(ctx, l.DB.DB) }
		updatesDone := make(chan struct{})
		go func() { defer close(updatesDone); p.updates.Run(ctx) }()
		defer func() { stopPanel(); <-updatesDone }()
	}
	if sshAddress != "" {
		panelAddr := listener.Addr().(*net.TCPAddr)
		ip := panelAddr.IP
		if ip.IsUnspecified() {
			if ip.To4() != nil {
				ip = net.IPv4(127, 0, 0, 1)
			} else {
				ip = net.IPv6loopback
			}
		}
		stopSSH, err := startSSH(ctx, sshAddress, net.JoinHostPort(ip.String(), strconv.Itoa(panelAddr.Port)), l, monitor)
		if err != nil {
			return err
		}
		defer stopSSH()
	}
	var requests sync.WaitGroup
	var requestMu sync.Mutex
	requestsClosed := false
	handler := p.routes()
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestMu.Lock()
			if requestsClosed {
				requestMu.Unlock()
				respondError(w, http.StatusServiceUnavailable, "o painel está encerrando")
				return
			}
			requests.Add(1)
			requestMu.Unlock()
			defer requests.Done()
			handler.ServeHTTP(w, r)
		}),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdownCtx)
		srv.Close()
	}()

	if startup != nil {
		go func() {
			select {
			case <-time.After(startupConfirmDelay):
				if err := startup.Confirm(); err != nil {
					log.Printf("atualização: confirmar a versão nova: %v", err)
					return
				}
				p.updates.AnnounceOutcome()
			case <-ctx.Done():
			}
		}()
	}
	log.Printf("painel em %s://%s (núcleos do ambiente: %s, do gerador: %s)", scheme, address, l.Config.TargetCPUs, l.Config.GeneratorCPUs)
	if cert.Enabled() {
		err = srv.ServeTLS(listener, cert.Certificate, cert.Key)
	} else {
		err = srv.Serve(listener)
	}
	stopPanel()
	<-shutdownDone
	requestMu.Lock()
	requestsClosed = true
	requestMu.Unlock()
	requests.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		log.Print("encerrando: aguardando a execução atual derrubar o ambiente...")
		<-queueDone
		if restartRequested.Load() {
			return ErrRestart
		}
		return nil
	}
	return err
}

// routes builds the authenticated API, protected files, and the public SPA.
func (p *panel) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/demo", p.demoStatus)
	if p.lab != nil && p.lab.Demo {
		mux.HandleFunc("POST /api/demo/sessao", p.demoSession)
	}
	mux.HandleFunc("POST /api/auth/entrar", p.login)
	mux.HandleFunc("POST /api/auth/configurar", p.setup)
	mux.HandleFunc("POST /api/auth/solicitar", p.requestAccess)
	mux.HandleFunc("GET /api/auth/eu", p.me)
	mux.HandleFunc("POST /api/auth/sair", p.logout)
	mux.HandleFunc("POST /api/auth/senha", p.changePassword)
	mux.HandleFunc("GET /api/usuarios", p.listUsers)
	mux.HandleFunc("POST /api/usuarios", p.createUser)
	mux.HandleFunc("PUT /api/usuarios/{id}", p.updateUser)
	mux.HandleFunc("DELETE /api/usuarios/{id}", p.deleteUser)
	mux.HandleFunc("GET /api/eu/chaves", p.listKeys)
	mux.HandleFunc("POST /api/eu/chaves", p.addKey)
	mux.HandleFunc("DELETE /api/eu/chaves/{id}", p.deleteKey)
	mux.HandleFunc("GET /api/relatos/opcoes", p.reportOptions)
	mux.HandleFunc("GET /api/relatos", p.listReports)
	mux.HandleFunc("POST /api/relatos", p.createReport)
	mux.HandleFunc("GET /api/relatos/{id}/anexos/{nome}", p.reportAttachment)
	mux.HandleFunc("POST /api/relatos/{id}/reenviar", p.retryReport)
	mux.HandleFunc("GET /api/github", p.githubStatus)
	mux.HandleFunc("POST /api/github/conectar", p.githubConnect)
	mux.HandleFunc("POST /api/github/conectar/verificar", p.githubConnectPoll)
	mux.HandleFunc("DELETE /api/github", p.githubDisconnect)
	mux.HandleFunc("GET /api/notificacoes", p.listNotifications)
	mux.HandleFunc("POST /api/notificacoes/lidas", p.markNotificationsRead)
	mux.HandleFunc("GET /api/notificacoes/eventos", p.notificationEvents)
	mux.HandleFunc("GET /api/saude", p.health)
	mux.HandleFunc("POST /api/interno/drenar", p.drain)
	mux.HandleFunc("GET /api/interno/aovivo", p.internalLive)
	mux.HandleFunc("GET /api/aovivo", p.live)
	mux.HandleFunc("POST /gancho/{id}", p.webhook)
	mux.HandleFunc("GET /api/execucoes", p.listRuns)
	mux.HandleFunc("GET /api/versao", p.version)
	mux.HandleFunc("GET /api/diagnostico", p.diagnostics)
	mux.HandleFunc("GET /api/servidor", p.serverStatus)
	mux.HandleFunc("POST /api/servidor/backup", p.manualBackup)
	mux.HandleFunc("GET /api/servidor/estado", p.stateStatus)
	mux.HandleFunc("GET /api/servidor/estado/exportar", p.exportState)
	mux.HandleFunc("POST /api/servidor/estado/importar", p.importState)
	mux.HandleFunc("DELETE /api/servidor/estado/importar", p.cancelImport)
	mux.HandleFunc("POST /api/servidor/estado/aplicar", p.applyImport)
	mux.HandleFunc("GET /api/servidor/atualizacao", p.updateStatus)
	mux.HandleFunc("POST /api/servidor/atualizacao/preparar", p.updatePrepare)
	mux.HandleFunc("POST /api/servidor/atualizacao/aplicar", p.updateApply)
	mux.HandleFunc("DELETE /api/servidor/atualizacao/agendada", p.updateCancel)
	mux.HandleFunc("GET /api/execucoes/{id}", p.run)
	mux.HandleFunc("POST /api/execucoes/{id}/relatorio/regerar", p.regenerateReport)
	mux.HandleFunc("GET /api/execucoes/{id}/eventos", p.events)
	mux.HandleFunc("POST /api/execucoes/{id}/cancelar", p.cancel)
	mux.HandleFunc("POST /api/execucoes/{id}/repetir", p.repeatRun)
	mux.HandleFunc("GET /api/comparar", p.compare)
	mux.HandleFunc("GET /api/novo", p.newUpload)
	mux.HandleFunc("POST /api/envios", p.receive)
	mux.HandleFunc("GET /api/envios/{id}/configuracao", p.configuration)
	mux.HandleFunc("POST /api/envios/{id}/execucoes", p.execute)
	mux.HandleFunc("GET /api/projetos", p.projects)
	mux.HandleFunc("POST /api/projetos", p.createProject)
	mux.HandleFunc("GET /api/projetos/{id}", p.project)
	mux.HandleFunc("PUT /api/projetos/{id}", p.editProject)
	mux.HandleFunc("DELETE /api/projetos/{id}", p.deleteProject)
	mux.HandleFunc("POST /api/projetos/{id}/sincronizar", p.syncProject)
	mux.HandleFunc("GET /api/projetos/{id}/branches", p.projectBranches)
	mux.HandleFunc("GET /api/projetos/{id}/verificar", p.checkRef)
	mux.HandleFunc("POST /api/projetos/{id}/envios", p.uploadRef)
	mux.HandleFunc("GET /api/projetos/{id}/condicoes", p.projectConditions)
	mux.HandleFunc("GET /api/projetos/{id}/historico", p.projectHistory)
	mux.HandleFunc("PUT /api/projetos/{id}/referencias/{condicao}", p.setBaseline)
	mux.HandleFunc("DELETE /api/projetos/{id}/referencias/{condicao}", p.removeBaseline)
	mux.HandleFunc("DELETE /api/projetos/{id}/montagem", p.forgetSetup)
	mux.HandleFunc("POST /api/projetos/{id}/participar", p.joinProject)
	mux.HandleFunc("POST /api/projetos/{id}/membros", p.addMember)
	mux.HandleFunc("DELETE /api/projetos/{id}/membros/{usuario}", p.removeMember)
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		respondError(w, http.StatusNotFound, "rota desconhecida")
	})
	// Files served as-is (opened in another tab or downloaded).
	mux.HandleFunc("GET /execucoes/{id}/relatorio.html", p.downloadReport)
	mux.HandleFunc("GET /execucoes/{id}/log", p.log)
	mux.HandleFunc("GET /execucoes/{id}/arquivos/{nome}", p.file)
	mux.HandleFunc("GET /modelo.zip", p.template)
	// Everything else is the SPA: the Vue router resolves /, /novo, /execucoes/{id}...
	mux.Handle("GET /", serveSPA())

	return p.protect(p.demoBarrier(p.migrationBarrier(mux)))
}

// serveSPA serves the Vue build files; any other route gets index.html and the
// browser router decides the page. Files in assets/ carry a hash in the name and
// can be cached forever; index.html cannot.
func serveSPA() http.Handler {
	dist, _ := fs.Sub(labcarga.Web, "web/dist/painel")
	files := http.FileServerFS(dist)
	index, indexErr := fs.ReadFile(dist, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if st, err := fs.Stat(dist, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(name, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		if indexErr != nil {
			http.Error(w, "o painel não foi compilado: rode ./construir.sh", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(index)
	})
}

func respondJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		log.Printf("json: %v", err)
		http.Error(w, "erro ao montar a resposta", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(b)
}

func respondError(w http.ResponseWriter, status int, msg string) {
	respondJSON(w, status, map[string]string{"erro": msg})
}

// readBody decodes a request JSON body; responds 400 and returns false on failure.
func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil {
		respondError(w, http.StatusBadRequest, "pedido inválido: "+err.Error())
		return false
	}
	return true
}

// paramsJSON carries part names already resolved by the lab catalog.
type paramsJSON struct {
	lab.Params
	DBName    string `json:"nome_banco"`
	RedisName string `json:"nome_redis"`
}

func withNames(p lab.Params) paramsJSON {
	return paramsJSON{Params: p, DBName: p.DBName(), RedisName: p.RedisName()}
}

// runJSON is the run plus what the panel computes from it. The shallower
// params field overrides the one in the embedded Run.
type runJSON struct {
	*lab.Run
	Params      paramsJSON      `json:"parametros"`
	Active      bool            `json:"ativa"`
	ProgressBar lab.ProgressBar `json:"barra"`
}

func toJSON(e *lab.Run) runJSON {
	return runJSON{Run: e, Params: withNames(e.Params), Active: e.Active(), ProgressBar: e.ProgressBar()}
}

func listJSON(runs []*lab.Run) []runJSON {
	l := make([]runJSON, 0, len(runs))
	for _, e := range runs {
		l = append(l, toJSON(e))
	}
	return l
}

func (p *panel) listRuns(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, map[string]any{"execucoes": listJSON(p.lab.ListRuns())})
}

// logJSON feeds the log viewer: the end of the file, already classified.
type logJSON struct {
	Lines   []LogLine `json:"linhas"`
	Omitted int64     `json:"omitido"`  // bytes from the start left out
	Pos     int64     `json:"pos"`      // file position after the last line
	Full    string    `json:"completo"` // link to the full file
}

func (p *panel) run(w http.ResponseWriter, r *http.Request) {
	e, err := p.lab.LoadRun(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "teste não encontrado")
		return
	}
	dir := p.lab.RunDir(e.ID)
	rep, _ := p.lab.ReadReport(e.ID)
	others := []runJSON{}
	project, _ := p.lab.RunProjectID(e.ID)
	if rep != nil && project != "" {
		completed, _ := p.lab.ProjectCompletedRuns(project)
		for _, x := range completed {
			if x.ID != e.ID {
				others = append(others, toJSON(x))
			}
		}
	}
	lines, omitted, pos := readLog(filepath.Join(dir, "log.txt"), false, !e.Active())
	data := map[string]any{
		"execucao": toJSON(e), "relatorio": rep, "outras": others, "posicao": p.lab.QueuePosition(e.ID),
		"log": logJSON{Lines: lines, Omitted: omitted, Pos: pos, Full: "/execucoes/" + e.ID + "/log"},
	}
	if project != "" {
		data["projeto_id"] = project
		if ref, err := p.lab.ConditionBaseline(project, e.Condition); err == nil {
			data["referencia"] = ref
		}
	}
	if lines, omitted, pos := readLog(filepath.Join(dir, "app.log"), true, true); len(lines) > 0 {
		data["log_app"] = logJSON{Lines: lines, Omitted: omitted, Pos: pos, Full: "/execucoes/" + e.ID + "/arquivos/app.log"}
	}
	respondJSON(w, http.StatusOK, data)
}

func (p *panel) regenerateReport(w http.ResponseWriter, r *http.Request) {
	e, err := p.lab.LoadRun(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "teste não encontrado")
		return
	}
	u := requestUser(r)
	if u.Role != "admin" && (e.UserID == 0 || e.UserID != u.ID) {
		respondError(w, http.StatusForbidden, "somente o responsável pelo teste ou um administrador pode regerar o relatório")
		return
	}
	if e.Status != lab.StatusDone {
		respondError(w, http.StatusConflict, "o teste ainda não está concluído")
		return
	}
	rep, err := p.lab.GenerateReport(e, lab.CountCPUs(p.lab.Config.GeneratorCPUs))
	if err != nil {
		respondError(w, http.StatusInternalServerError, "não foi possível regerar o relatório: "+err.Error())
		return
	}
	e.Verdict = &rep.Verdict
	if err := p.lab.Save(e); err != nil {
		respondError(w, http.StatusInternalServerError, "não foi possível salvar o veredito")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) cancel(w http.ResponseWriter, r *http.Request) {
	e, err := p.lab.LoadRun(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "teste não encontrado")
		return
	}
	u := requestUser(r)
	if u.Role != "admin" && (e.UserID == 0 || e.UserID != u.ID) {
		respondError(w, http.StatusForbidden, "sem permissão para cancelar este teste")
		return
	}
	if err := p.lab.Cancel(r.PathValue("id")); err != nil {
		respondError(w, http.StatusConflict, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) compare(w http.ResponseWriter, r *http.Request) {
	ids := r.URL.Query()["id"]
	if len(ids) < 2 || len(ids) > 6 {
		respondError(w, http.StatusBadRequest, "marque de dois a seis testes diferentes para comparar")
		return
	}
	seen := make(map[string]bool, len(ids))
	var runs []*lab.Run
	var reports []*lab.Report
	for _, id := range ids {
		if seen[id] {
			respondError(w, http.StatusBadRequest, "marque testes diferentes para comparar")
			return
		}
		seen[id] = true
		e, err := p.lab.LoadRun(id)
		if err != nil {
			respondError(w, http.StatusNotFound, "teste não encontrado")
			return
		}
		rep, err := p.lab.ReadReport(id)
		if err != nil || e.Status != lab.StatusDone {
			respondError(w, http.StatusConflict, "as execuções precisam estar concluídas e ter relatório")
			return
		}
		runs = append(runs, e)
		reports = append(reports, rep)
	}
	base := runs[0]
	var repetitions []*lab.Report
	project, _ := p.lab.RunProjectID(base.ID)
	if base.Condition != "" && base.Commit != "" && project != "" {
		completed, _ := p.lab.ProjectCompletedRuns(project)
		for _, e := range completed {
			if e.ID == base.ID || e.Condition != base.Condition || e.Commit != base.Commit {
				continue
			}
			if rep, err := p.lab.ReadReport(e.ID); err == nil {
				repetitions = append(repetitions, rep)
			}
		}
	}
	differences := make([][]string, len(runs))
	for i := 1; i < len(runs); i++ {
		differences[i] = lab.PartDifferences(base.Params, runs[i].Params)
		if base.Condition != runs[i].Condition {
			differences[i] = append(differences[i], "Condições de teste diferentes; fatores além das peças podem ter mudado.")
		}
	}
	respondJSON(w, http.StatusOK, map[string]any{"comparacao": lab.Compare(runs, reports, repetitions), "diferencas": differences})
}

// agentPrompt is the text to paste into an AI agent (Claude Code, Copilot...) to
// generate scenarios, the seeder and the per-route metrics provider; it embeds the
// whole lab.js and the provider for the agent.
var agentPrompt = func() string {
	tmpl, _ := labcarga.Runtime.ReadFile("runtime/k6/prompt-agente.md")
	labJS, _ := labcarga.Runtime.ReadFile("runtime/k6/lab.js")
	provider, _ := labcarga.Runtime.ReadFile("runtime/k6/LabCargaServiceProvider.php")
	return strings.NewReplacer("{{LAB_JS}}", string(labJS), "{{LAB_PROVIDER}}", string(provider)).Replace(string(tmpl))
}()

func (p *panel) newUpload(w http.ResponseWriter, r *http.Request) {
	respondJSON(w, http.StatusOK, map[string]any{"solicitante": requestUser(r).Name,
		"limite_mb": p.lab.Config.MaxZipMB, "prompt": agentPrompt})
}

// receive writes form parts straight to disk (zips can be hundreds of MB, and
// /tmp is often in memory) and extracts the upload.
func (p *panel) receive(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) { respondError(w, http.StatusUnprocessableEntity, msg) }
	readErr := func(err error) string {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return fmt.Sprintf("o envio passa do limite de %d MB", p.lab.Config.MaxZipMB)
		}
		return "falha ao receber os arquivos: " + err.Error()
	}
	r.Body = http.MaxBytesReader(w, r.Body, (p.lab.Config.MaxZipMB+20)<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		fail("formulário inválido")
		return
	}
	tmp, err := os.MkdirTemp(p.lab.UploadDir(""), ".recebendo-")
	if err != nil {
		fail(err.Error())
		return
	}
	defer os.RemoveAll(tmp)

	var project, db string
	var zipFile, zipName, scenFile, scenName string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(readErr(err))
			return
		}
		if part.FileName() == "" {
			b, _ := io.ReadAll(io.LimitReader(part, 4096))
			v := strings.TrimSpace(string(b))
			switch part.FormName() {
			case "projeto":
				project = v
			case "banco":
				db = v
			}
			continue
		}
		var target string
		switch part.FormName() {
		case "app":
			zipName, target = part.FileName(), filepath.Join(tmp, "app.zip")
			zipFile = target
		case "cenarios":
			scenName = part.FileName()
			target = filepath.Join(tmp, "cenarios"+strings.ToLower(filepath.Ext(scenName)))
			scenFile = target
		default:
			continue
		}
		f, err := os.Create(target)
		if err == nil {
			_, err = io.Copy(f, part)
			f.Close()
		}
		if err != nil {
			fail(readErr(err))
			return
		}
	}

	switch {
	case db != "mysql" && db != "pgsql":
		fail("escolha o banco de dados que a aplicação usa")
	case project == "" || len(project) > 80:
		fail("informe o nome do projeto")
	case zipFile == "" || !strings.EqualFold(filepath.Ext(zipName), ".zip"):
		fail("envie o código da aplicação em um arquivo .zip")
	default:
		u := requestUser(r)
		upload, err := p.lab.ReceiveUpload(project, u.Name, db, zipName, zipFile, scenName, scenFile, u.ID)
		if err != nil {
			fail(err.Error())
			return
		}
		respondJSON(w, http.StatusCreated, map[string]string{"id": upload.ID})
	}
}

// configOptions are the lists of the configuration form.
type configOptions struct {
	DBImages    []lab.ImageOption `json:"imagens_banco"`
	RedisImages []lab.ImageOption `json:"imagens_redis"`
	Engines     map[string]string `json:"motores"`
	Durations   []string          `json:"duracoes"`
	CPUs        []string          `json:"cpus"`
	Memories    []string          `json:"memorias"`
	SmallMemory []string          `json:"memorias_pequenas"`
	PHPVersions []string          `json:"versoes_php"`
	Ramps       []int             `json:"rampas"`
}

func (p *panel) configuration(w http.ResponseWriter, r *http.Request) {
	u, err := p.lab.LoadUpload(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "envio não encontrado")
		return
	}
	// Re-run detection: covers old uploads and lab improvements.
	uploadDir := p.lab.UploadDir(u.ID)
	u.Detection = lab.Detect(filepath.Join(uploadDir, "codigo"), filepath.Join(uploadDir, "cenarios"))
	p.lab.SaveUpload(u)
	// What the project itself asks for (compose/Dockerfile detection + lab-carga/montagem.json):
	// the "Seguir a configuração do projeto" option of the form.
	detected := lab.DefaultParams(u)
	par := detected
	var project *lab.Project
	if u.Repository != "" {
		project, _ = p.lab.LoadProject(u.Repository)
		if project != nil && u.CreatedAt.Before(project.CreatedAt) {
			project = nil
		}
	}
	// Repository project: start from the saved setup (the last configured test).
	if project != nil && project.Setup != nil {
		par = lab.AdjustToUpload(*project.Setup, u)
	}
	// "Run again": start from the params of a previous run of this upload (or the same project).
	if base, err := p.lab.LoadRun(r.URL.Query().Get("base")); err == nil {
		projectID, _ := p.lab.RunProjectID(base.ID)
		if base.Upload == u.ID || (project != nil && projectID == project.ID) {
			par = lab.AdjustToUpload(base.Params, u)
		}
	}
	resolved := lab.VariantParams(u, detected)
	cpus := withValues([]string{"0.25", "0.5", "1", "2", "4"}, par.AppCPU, par.DBCPU, par.WebCPU, par.RedisCPU,
		detected.AppCPU, detected.DBCPU, detected.WebCPU, detected.RedisCPU)
	memories := withValues([]string{"512m", "1g", "2g", "4g", "8g"}, par.AppMem, par.DBMem, detected.AppMem, detected.DBMem)
	smallMemory := withValues([]string{"128m", "256m", "512m", "1g", "2g"}, par.WebMem, par.RedisMem, detected.WebMem, detected.RedisMem)
	for _, v := range u.Detection.Variants {
		vp, ok := resolved[v.Name]
		if !ok {
			continue
		}
		cpus = withValues(cpus, vp.AppCPU, vp.DBCPU, vp.WebCPU, vp.RedisCPU)
		memories = withValues(memories, vp.AppMem, vp.DBMem)
		smallMemory = withValues(smallMemory, vp.WebMem, vp.RedisMem)
	}
	data := map[string]any{"envio": u, "parametros": withNames(par), "padrao_projeto": withNames(detected), "opcoes": configOptions{
		DBImages: lab.DBImages, RedisImages: lab.RedisImages, Engines: lab.EngineNames,
		Durations: []string{"30s", "1m", "2m", "5m", "10m", "15m", "30m", "60m"},
		// withValues: current values (from the setup or another run) appear in
		// the lists instead of being silently replaced.
		CPUs: cpus, Memories: memories, SmallMemory: smallMemory,
		PHPVersions: lab.PHPVersions,
		Ramps:       []int{0, 5, 10, 20, 30, 60},
	}}
	if project != nil {
		data["projeto"] = withoutSecret(project)
	}
	// Each variant over the project's own setup (not over the last run): the parts it does
	// not pin come from the project, never inherited from another test.
	if len(resolved) > 0 {
		variants := make(map[string]paramsJSON, len(resolved))
		for name, vp := range resolved {
			variants[name] = withNames(vp)
		}
		data["variantes"] = variants
	}
	respondJSON(w, http.StatusOK, data)
}

func withValues(list []string, values ...string) []string {
	for _, v := range values {
		if v != "" && !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	return list
}

type runRequest struct {
	Params lab.Params `json:"parametros"`
	Branch string     `json:"branch"`
	// Default project setup: used by automatic tests on each new commit.
	SaveSetup bool `json:"salvar_montagem"`
}

func (p *panel) execute(w http.ResponseWriter, r *http.Request) {
	u, err := p.lab.LoadUpload(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "envio não encontrado")
		return
	}
	var req runRequest
	if !readBody(w, r, &req) {
		return
	}
	if u.Repository != "" && req.Branch != "" {
		u.Branch = req.Branch
	}
	par := req.Params
	par.DBImage, par.RedisImage = strings.TrimSpace(par.DBImage), strings.TrimSpace(par.RedisImage)
	// Engine changed but the catalog image of the other remained: use the default of the chosen engine.
	if o := lab.FindImage(lab.DBImages, par.DBImage); o != nil && o.Engine != par.DB {
		par.DBImage = lab.DefaultImage(lab.DBImages, par.DB)
	}
	if par.AppPort == 0 {
		par.AppPort = 80
	}
	if par.Variables == nil {
		par.Variables = map[string]string{}
	}
	user := requestUser(r)
	e, err := p.lab.NewRun(u, par, user.Name, user.ID)
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	// Only those who may edit the project pin its setup; the test itself runs for anyone.
	if pr, err := p.lab.LoadProject(u.Repository); u.Repository != "" && req.SaveSetup && err == nil && !u.CreatedAt.Before(pr.CreatedAt) && canEditProject(user, pr) {
		if err := p.lab.SaveSetup(u.Repository, e.Params); err != nil {
			log.Printf("montagem do projeto %s: %v", u.Repository, err)
		}
	}
	p.lab.Enqueue(e.ID)
	respondJSON(w, http.StatusCreated, map[string]string{"id": e.ID})
}

// downloadReport is the downloadable report: a single HTML that opens without the lab.
// The Vue report component itself (web/dist/relatorio) goes inside, with the data.
func (p *panel) downloadReport(w http.ResponseWriter, r *http.Request) {
	e, err := p.lab.LoadRun(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rep, err := p.lab.ReadReport(e.ID)
	if err != nil {
		http.Error(w, "esta execução não tem relatório", http.StatusNotFound)
		return
	}
	js, errJS := labcarga.Web.ReadFile("web/dist/relatorio/relatorio.js")
	css, errCSS := labcarga.Web.ReadFile("web/dist/relatorio/relatorio.css")
	if errJS != nil || errCSS != nil {
		http.Error(w, "o painel não foi compilado: rode ./construir.sh", http.StatusServiceUnavailable)
		return
	}
	// json.Marshal escapes <, > and &: the JSON does not close the <script> tag early.
	data, err := json.Marshal(map[string]any{"execucao": toJSON(e), "relatorio": rep})
	if err != nil {
		http.Error(w, "erro ao montar o relatório", http.StatusInternalServerError)
		return
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `<!doctype html>
<html lang="pt-BR">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Teste de carga · %s · %s</title>
<style>%s</style>
</head>
<body>
<div id="relatorio"></div>
<script id="dados-relatorio" type="application/json">%s</script>
<script>%s</script>
</body>
</html>
`, html.EscapeString(e.Project), e.CreatedAt.Format("02/01/2006 15:04"), css, data, closeScript.ReplaceAll(js, []byte(`<\/script`)))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="relatorio-carga-%s.html"`, e.ID))
	w.Write(b.Bytes())
}

var closeScript = regexp.MustCompile(`(?i)</script`)

func (p *panel) log(w http.ResponseWriter, r *http.Request) {
	if _, err := p.lab.LoadRun(r.PathValue("id")); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.ServeFile(w, r, filepath.Join(p.lab.RunDir(r.PathValue("id")), "log.txt"))
}

var fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (p *panel) file(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("nome")
	if _, err := p.lab.LoadRun(r.PathValue("id")); err != nil || !fileName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(p.lab.RunDir(r.PathValue("id")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	if info, err := root.Lstat(name); err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	switch filepath.Ext(name) {
	case ".csv", ".tsv", ".txt", ".log", ".jsonl":
		h.Set("Content-Type", "text/plain; charset=utf-8")
	case ".json":
		h.Set("Content-Type", "application/json")
	case ".gz":
		h.Set("Content-Type", "application/gzip")
	case ".html":
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; worker-src blob:; base-uri 'none'; form-action 'none'")
	default:
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// template serves a .zip with what the dev copies into the project: lab.js, an
// example scenario, and a load seeder.
func (p *panel) template(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, a := range [][2]string{
		{"runtime/k6/lab.js", "lab-carga/lab.js"},
		{"runtime/k6/exemplo.js", "lab-carga/exemplo.js"},
		{"runtime/k6/LabCargaSeeder.php", "database/seeders/LabCargaSeeder.php"},
	} {
		b, _ := labcarga.Runtime.ReadFile(a[0])
		f, _ := z.CreateHeader(&zip.FileHeader{Name: a[1], Method: zip.Deflate, Modified: time.Now()})
		f.Write(b)
	}
	z.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="lab-carga-modelo.zip"`)
	w.Write(buf.Bytes())
}

// Anyone logged in views and tests every project. Members change the settings;
// the owner (or an admin) manages members. Projects without an owner predate
// ownership and stay shared.
func canEditProject(u auth.User, pr *lab.Project) bool {
	return u.Role == "admin" || pr.Shared() || pr.IsMember(u.ID)
}

func canManageMembers(u auth.User, pr *lab.Project) bool {
	return u.Role == "admin" || pr.Shared() || pr.OwnerID == u.ID
}

// Deleting stays with admins; the owner may also delete their project.
func canDeleteProject(u auth.User, pr *lab.Project) bool {
	return u.Role == "admin" || (!pr.Shared() && pr.OwnerID == u.ID)
}

// withoutSecret copies the project without the webhook token.
func withoutSecret(pr *lab.Project) *lab.Project {
	c := *pr
	c.Secret = ""
	c.Repo = lab.SanitizeRepo(c.Repo)
	c.Error = lab.SanitizeRepoError(c.Error)
	return &c
}

type projectListItem struct {
	*lab.Project
	Mine bool `json:"meu"`
}

func (p *panel) projects(w http.ResponseWriter, r *http.Request) {
	u := requestUser(r)
	list := []projectListItem{}
	for _, pr := range p.lab.ListProjects() {
		list = append(list, projectListItem{Project: withoutSecret(pr), Mine: pr.IsMember(u.ID)})
	}
	respondJSON(w, http.StatusOK, map[string]any{"projetos": list,
		"sincronizando": p.lab.SyncingNow(), "solicitante": u.Name})
}

// projectForm holds the editable fields of a project.
type projectForm struct {
	Name          string   `json:"nome"`
	Repo          string   `json:"repo"`
	DefaultBranch string   `json:"branch_padrao"`
	TrackBranches []string `json:"acompanhar"`
	DB            string   `json:"banco"`
	Interval      int      `json:"intervalo_min"`
	RunOnUpdate   bool     `json:"rodar_ao_atualizar"`
}

func (f projectForm) apply(pr *lab.Project) {
	if f.DB != pr.DB {
		pr.DetectDB = false // explicit choice prevails over .env.example
	}
	pr.Name = strings.TrimSpace(f.Name)
	pr.Repo = strings.TrimSpace(f.Repo)
	pr.DefaultBranch = strings.TrimSpace(f.DefaultBranch)
	pr.TrackBranches = f.TrackBranches
	pr.DB = f.DB
	pr.Interval = f.Interval
	pr.RunOnUpdate = f.RunOnUpdate
}

// respondDuplicateRepo answers 409 pointing to the project that already has the repository.
func (p *panel) respondDuplicateRepo(w http.ResponseWriter, r *http.Request, dup *lab.DuplicateRepoError) {
	member := false
	if pr, err := p.lab.LoadProject(dup.ID); err == nil {
		member = pr.IsMember(requestUser(r).ID)
	}
	respondJSON(w, http.StatusConflict, map[string]any{"erro": dup.Error(), "projeto": dup.ID, "nome": dup.Name, "membro": member})
}

// createProject needs only the repository link: name, default branch (remote HEAD)
// and database (.env.example, on the first fetch) are derived and editable later.
func (p *panel) createProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo string `json:"repo"`
		Name string `json:"nome"`
	}
	if !readBody(w, r, &req) {
		return
	}
	u := requestUser(r)
	repo, err := lab.NormalizeNetworkRepo(req.Repo)
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	pr := &lab.Project{Repo: repo, Name: strings.TrimSpace(req.Name), DB: "mysql", DetectDB: true,
		Interval: 5, RunOnUpdate: true, Requester: u.Name, OwnerID: u.ID}
	if other := p.lab.FindProjectByRepo(pr.Repo, ""); other != nil {
		p.respondDuplicateRepo(w, r, &lab.DuplicateRepoError{ID: other.ID, Name: other.Name})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	repo, branch, err := lab.ResolveNetworkRepo(ctx, pr.Repo)
	if err != nil {
		respondRepoAccessError(w, err)
		return
	}
	pr.Repo, pr.DefaultBranch = repo, branch
	if pr.Name == "" {
		pr.Name = lab.RepoName(pr.Repo)
	}
	var dup *lab.DuplicateRepoError
	switch err := p.lab.NewProject(pr); {
	case errors.As(err, &dup):
		p.respondDuplicateRepo(w, r, dup)
		return
	case err != nil:
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	p.lab.RequestSync(pr.ID, true)
	respondJSON(w, http.StatusCreated, map[string]string{"id": pr.ID})
}

// respondRepoAccessError answers 422 when neither the link nor its SSH form reach the repository.
func respondRepoAccessError(w http.ResponseWriter, err error) {
	respondError(w, http.StatusUnprocessableEntity, "não foi possível acessar o repositório ("+err.Error()+
		"). Repositórios privados são acessados pela chave SSH do servidor, que precisa ter acesso "+
		"a eles no provedor: fale com quem administra o laboratório (veja docs/deploy.md).")
}

// projectJSON carries the saved setup with part names resolved.
type projectJSON struct {
	*lab.Project
	Setup *paramsJSON `json:"montagem,omitempty"`
}

type memberJSON struct {
	ID    int64  `json:"id"`
	Name  string `json:"nome"`
	Login string `json:"login"`
}

// projectMembers resolves owner and members to names; removed users are skipped.
func (p *panel) projectMembers(pr *lab.Project) (*memberJSON, []memberJSON) {
	members := []memberJSON{}
	if p.auth == nil {
		return nil, members
	}
	users, err := p.auth.ListUsers()
	if err != nil {
		log.Printf("projeto %s: membros: %v", pr.ID, err)
		return nil, members
	}
	byID := make(map[int64]memberJSON, len(users))
	for _, u := range users {
		byID[u.ID] = memberJSON{ID: u.ID, Name: u.Name, Login: u.Login}
	}
	var owner *memberJSON
	if m, ok := byID[pr.OwnerID]; ok {
		owner = &m
	}
	for _, id := range pr.Members {
		if m, ok := byID[id]; ok {
			members = append(members, m)
		}
	}
	return owner, members
}

func (p *panel) project(w http.ResponseWriter, r *http.Request) {
	pr, err := p.lab.LoadProject(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	runs, err := p.lab.ProjectRuns(pr.ID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "não foi possível carregar as execuções do projeto")
		return
	}
	var upload *lab.Upload
	if pr.Upload != "" {
		upload, _ = p.lab.LoadUpload(pr.Upload)
	}
	u := requestUser(r)
	canEdit := canEditProject(u, pr)
	webhook := ""
	if canEdit {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		webhook = fmt.Sprintf("%s://%s/gancho/%s?token=%s", scheme, r.Host, pr.ID, pr.Secret)
	}
	pr = withoutSecret(pr)
	pj := projectJSON{Project: pr}
	if pr.Setup != nil {
		m := withNames(*pr.Setup)
		pj.Setup = &m
	}
	owner, members := p.projectMembers(pr)
	respondJSON(w, http.StatusOK, map[string]any{"projeto": pj, "execucoes": listJSON(runs), "envio": upload,
		"motores": lab.EngineNames, "sincronizando": p.lab.SyncingNow() == pr.ID, "gancho": webhook,
		"dono": owner, "membros": members, "membro": pr.IsMember(u.ID), "pode_editar": canEdit,
		"pode_gerenciar_membros": canManageMembers(u, pr), "pode_remover": canDeleteProject(u, pr)})
}

// loadProjectFor loads the project and checks the permission; responds 404/403 on failure.
func (p *panel) loadProjectFor(w http.ResponseWriter, r *http.Request, allowed func(auth.User, *lab.Project) bool, denied string) (*lab.Project, bool) {
	pr, err := p.lab.LoadProject(r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return nil, false
	}
	if !allowed(requestUser(r), pr) {
		respondError(w, http.StatusForbidden, denied)
		return nil, false
	}
	return pr, true
}

const notMember = "apenas membros do projeto alteram as configurações; use Participar deste projeto"

// respondProjectUpdate maps errors from UpdateProject.
func (p *panel) respondProjectUpdate(w http.ResponseWriter, r *http.Request, err error) {
	var dup *lab.DuplicateRepoError
	switch {
	case errors.Is(err, os.ErrNotExist):
		respondError(w, http.StatusNotFound, "projeto não encontrado")
	case errors.As(err, &dup):
		p.respondDuplicateRepo(w, r, dup)
	case err != nil:
		respondError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (p *panel) editProject(w http.ResponseWriter, r *http.Request) {
	var f projectForm
	if !readBody(w, r, &f) {
		return
	}
	cur, ok := p.loadProjectFor(w, r, canEditProject, notMember)
	if !ok {
		return
	}
	// A changed link is resolved like on creation: private HTTPS links become the SSH address.
	f.Repo = strings.TrimSpace(f.Repo)
	if p.lab.Demo {
		f.Repo = cur.Repo
	}
	if f.Repo != cur.Repo {
		repo, err := lab.NormalizeNetworkRepo(f.Repo)
		if err != nil {
			respondError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		f.Repo = repo
		if other := p.lab.FindProjectByRepo(f.Repo, cur.ID); other != nil {
			p.respondDuplicateRepo(w, r, &lab.DuplicateRepoError{ID: other.ID, Name: other.Name})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		repo, _, err = lab.ResolveNetworkRepo(ctx, f.Repo)
		if err != nil {
			respondRepoAccessError(w, err)
			return
		}
		f.Repo = repo
	}
	_, err := p.lab.UpdateProject(r.PathValue("id"), func(pr *lab.Project) error {
		f.apply(pr)
		return lab.ValidateProject(pr)
	})
	p.respondProjectUpdate(w, r, err)
}

func (p *panel) joinProject(w http.ResponseWriter, r *http.Request) {
	_, err := p.lab.AddMember(r.PathValue("id"), requestUser(r).ID)
	p.respondProjectUpdate(w, r, err)
}

func (p *panel) addMember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Login string `json:"login"`
	}
	if !readBody(w, r, &req) {
		return
	}
	if _, ok := p.loadProjectFor(w, r, canManageMembers, "apenas o dono do projeto ou um administrador adiciona membros"); !ok {
		return
	}
	u, err := p.auth.UserByLogin(strings.TrimSpace(req.Login))
	switch {
	case errors.Is(err, auth.ErrNotFound):
		respondError(w, http.StatusNotFound, "nenhum usuário com este login")
		return
	case err != nil:
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	case !u.Active || u.Pending:
		respondError(w, http.StatusUnprocessableEntity, "este usuário ainda não tem acesso liberado")
		return
	}
	_, err = p.lab.AddMember(r.PathValue("id"), u.ID)
	p.respondProjectUpdate(w, r, err)
}

// removeMember: the owner or an admin removes anyone but the owner; a member may leave.
func (p *panel) removeMember(w http.ResponseWriter, r *http.Request) {
	user, err := strconv.ParseInt(r.PathValue("usuario"), 10, 64)
	if err != nil {
		respondError(w, http.StatusBadRequest, "usuário inválido")
		return
	}
	self := requestUser(r).ID == user
	allowed := func(u auth.User, pr *lab.Project) bool { return self || canManageMembers(u, pr) }
	if _, ok := p.loadProjectFor(w, r, allowed, "apenas o dono do projeto ou um administrador remove membros"); !ok {
		return
	}
	_, err = p.lab.RemoveMember(r.PathValue("id"), user)
	if errors.Is(err, lab.ErrOwnerMember) {
		respondError(w, http.StatusConflict, err.Error())
		return
	}
	p.respondProjectUpdate(w, r, err)
}

func (p *panel) projectBranches(w http.ResponseWriter, r *http.Request) {
	branches, err := p.lab.ListBranches(r.Context(), r.PathValue("id"))
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, branches)
}

func (p *panel) checkRef(w http.ResponseWriter, r *http.Request) {
	info, err := p.lab.CheckRef(r.Context(), r.PathValue("id"), r.URL.Query().Get("ref"))
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	respondJSON(w, http.StatusOK, info)
}

func (p *panel) uploadRef(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ref string `json:"ref"`
	}
	if !readBody(w, r, &req) {
		return
	}
	u := requestUser(r)
	upload, err := p.lab.CreateRefUpload(r.Context(), r.PathValue("id"), req.Ref, u.Name)
	if err != nil {
		respondError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, upload)
}

func (p *panel) syncProject(w http.ResponseWriter, r *http.Request) {
	if _, err := p.lab.LoadProject(r.PathValue("id")); err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	p.lab.RequestSync(r.PathValue("id"), true)
	time.Sleep(300 * time.Millisecond) // gives "buscando" time to appear
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) forgetSetup(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.loadProjectFor(w, r, canEditProject, notMember); !ok {
		return
	}
	_, err := p.lab.UpdateProject(r.PathValue("id"), func(pr *lab.Project) error {
		pr.Setup = nil
		return nil
	})
	if err != nil {
		respondError(w, http.StatusNotFound, "projeto não encontrado")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *panel) deleteProject(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.loadProjectFor(w, r, canDeleteProject, "apenas o dono do projeto ou um administrador remove o projeto"); !ok {
		return
	}
	if err := p.lab.DeleteProject(r.PathValue("id")); err != nil {
		respondError(w, http.StatusConflict, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// webhook is the push webhook (GitHub, GitLab, Gitea...): requests an immediate
// fetch of the project. Accepts the project token (in the URL or X-Gitlab-Token)
// or the GitHub/Gitea HMAC signature using the token as secret.
func (p *panel) webhook(w http.ResponseWriter, r *http.Request) {
	pr, err := p.lab.LoadProject(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 5<<20))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "evento excede o limite de 5 MiB", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "não foi possível ler o evento", http.StatusBadRequest)
		}
		return
	}
	if !webhookAuthorized(r, body, pr.Secret) {
		http.Error(w, "token inválido", http.StatusForbidden)
		return
	}
	branch := pushBranch(body)
	if !slices.Contains(pr.TrackBranches, branch) {
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintln(w, "branch não acompanhada")
		return
	}
	p.lab.RequestBranchSync(pr.ID, branch)
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintln(w, "busca agendada")
}

// pushBranch parses the ref shared by GitHub, GitLab, and Gitea push events.
func pushBranch(body []byte) string {
	var event struct {
		Ref string `json:"ref"`
	}
	if json.Unmarshal(body, &event) != nil || !strings.HasPrefix(event.Ref, "refs/heads/") {
		return ""
	}
	return strings.TrimPrefix(event.Ref, "refs/heads/")
}

func webhookAuthorized(r *http.Request, body []byte, secret string) bool {
	equal := func(a string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(secret)) == 1 }
	if equal(r.URL.Query().Get("token")) || equal(r.Header.Get("X-Gitlab-Token")) {
		return true
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	for _, h := range []string{r.Header.Get("X-Hub-Signature-256"), r.Header.Get("X-Gitea-Signature")} {
		if h = strings.TrimPrefix(h, "sha256="); h != "" && hmac.Equal([]byte(h), []byte(expected)) {
			return true
		}
	}
	return false
}
