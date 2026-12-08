package lab

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	demoWarning        = "Dados simulados para demonstração; não são medições reais nem indicam capacidade de produção. Nenhum Docker, k6 ou Git foi executado."
	demoBaselineCommit = "8b47f9a1c3e5d709a2b6c8d0e4f1357a9c2b6d80"
	demoCurrentCommit  = "c4e9a72d6f10b83a5c7d901e2f4a6b8c0d3e5f79"
)

// SeedDemo populates only the disposable lab selected by the demo launcher.
// Authentication users must already exist so ownership and baseline foreign keys are real.
func (l *Lab) SeedDemo(ownerID, memberID int64) error {
	if !l.Demo {
		return errors.New("os dados de demonstração exigem o modo demonstração")
	}
	if ownerID <= 0 || memberID <= 0 || ownerID == memberID {
		return errors.New("informe dono e membro distintos para a demonstração")
	}
	now := time.Now().Truncate(time.Second)
	u := &Upload{
		ID: "demo-upload", Project: "Loja Aurora", Requester: "Ana Martins", UserID: ownerID,
		DB: "mysql", File: "loja-aurora-demo.zip", Hash: demoCurrentCommit,
		CreatedAt: now.Add(-time.Hour), Repository: "demo-store", Commit: demoCurrentCommit,
		Branch: "main", Message: "Elimina consultas N+1 e adiciona índice no catálogo (simulado)",
	}
	if err := l.seedDemoSource(u); err != nil {
		return err
	}
	par := DefaultParams(u)
	if err := validate(u, &par); err != nil {
		return fmt.Errorf("montagem da demonstração: %w", err)
	}
	p := &Project{
		ID: "demo-store", Name: u.Project, Repo: "https://example.invalid/demo/loja-aurora.git",
		DefaultBranch: "main", TrackBranches: []string{"main", "before-optimization"},
		BranchCommits: map[string]string{"main": demoCurrentCommit, "before-optimization": demoBaselineCommit},
		DB:            u.DB, Requester: u.Requester, CreatedAt: now.Add(-24 * time.Hour), OwnerID: ownerID,
		Members: []int64{ownerID, memberID}, Setup: &par, Commit: u.Commit, Message: u.Message,
		Upload: u.ID, CheckedAt: &now, UpdatedAt: &now,
	}
	if err := os.MkdirAll(l.projectDir(p.ID), 0o755); err != nil {
		return err
	}
	if err := l.saveProject(p); err != nil {
		return err
	}
	baseline := *u
	baseline.ID, baseline.Branch, baseline.Commit = "demo-upload-baseline", "before-optimization", demoBaselineCommit
	baseline.Hash, baseline.CreatedAt = baseline.Commit, now.Add(-2*time.Hour)
	baseline.Message = "Catálogo com consultas N+1 e busca sem índice (simulado)"
	if err := l.seedDemoSource(&baseline); err != nil {
		return err
	}
	condition := l.conditionSignature(par, par.DB)
	for _, seed := range []struct {
		id     string
		upload *Upload
	}{
		{"demo-baseline", &baseline},
		{"demo-current", u},
	} {
		started := seed.upload.CreatedAt.Add(time.Minute)
		e := &Run{
			ID: seed.id, Upload: seed.upload.ID, Project: p.Name, Condition: condition,
			Requester: u.Requester, UserID: ownerID, DB: par.DB, Params: par,
			Status: StatusQueued, Steps: expectedSteps(par), Branch: seed.upload.Branch,
			Commit: seed.upload.Commit, CreatedAt: seed.upload.CreatedAt,
		}
		if err := os.MkdirAll(l.RunDir(e.ID), 0o755); err != nil {
			return err
		}
		if err := e.start(started); err != nil {
			return err
		}
		l.demoEnvironment(e)
		if err := l.Save(e); err != nil {
			return err
		}
		if err := l.demoResults(context.Background(), e); err != nil {
			return err
		}
		for i := range e.Steps {
			begin, end := started.Add(time.Duration(i)*time.Second), started.Add(time.Duration(i+1)*time.Second)
			e.Steps[i].StartedAt, e.Steps[i].FinishedAt = &begin, &end
			e.Steps[i].Status, e.Steps[i].Estimate = StepOK, 1
		}
		if err := e.Finish(StatusDone, "", started.Add(12*time.Second)); err != nil {
			return err
		}
		if err := l.Save(e); err != nil {
			return err
		}
		log := fmt.Sprintf("DEMONSTRAÇÃO — %s\nProjeto: %s\nVersão: %s\n%s\n%s\n", demoWarning, p.Name, e.Branch, seed.upload.Message, e.Verdict.Summary)
		if err := os.WriteFile(filepath.Join(l.RunDir(e.ID), "log.txt"), []byte(log), 0o644); err != nil {
			return err
		}
	}
	return l.SetBaseline(p.ID, condition, "demo-baseline", ownerID)
}

// Minimal source fixtures keep the real Detect/configuration path useful. They are
// examples for inspection, not an application to build or execute in demo mode.
func (l *Lab) seedDemoSource(u *Upload) error {
	u.Size = 0
	files := map[string]string{
		"codigo/composer.json": `{"name":"demo/loja-aurora","require":{"php":"^8.3","laravel/framework":"^12.0","predis/predis":"^3.0"}}`,
		"codigo/composer.lock": `{"packages":[{"name":"laravel/framework","version":"v12.20.0"},{"name":"predis/predis","version":"v3.0.1"}]}`,
		"codigo/.env.example":  "APP_NAME=\"Loja Aurora — demonstração\"\nDB_CONNECTION=mysql\nCACHE_STORE=redis\nSESSION_DRIVER=redis\nQUEUE_CONNECTION=database\nDEMO_CUSTOMERS=1000\n",
		"codigo/database/seeders/LabCargaSeeder.php": `<?php
namespace Database\Seeders;
use Illuminate\Database\Seeder;
use Illuminate\Support\Facades\DB;
class LabCargaSeeder extends Seeder {
    public function run(): void {
        $count = (int) env('DEMO_CUSTOMERS', 1000);
        for ($i = 1; $i <= $count; $i++) {
            DB::table('customers')->insert(['name' => 'Cliente de demonstração '.$i, 'email' => 'cliente'.$i.'@example.invalid']);
        }
        for ($i = 1; $i <= 200; $i++) {
            DB::table('products')->insert(['name' => 'Produto de demonstração '.$i, 'price' => 49.90, 'stock' => 100]);
        }
    }
}
`,
		"cenarios/catalog.js": `// Exemplo de fluxo; o modo demonstração não executa este arquivo.
import http from 'k6/http';
import { check, sleep } from 'k6';
export default function () {
    const response = http.get(__ENV.BASE_URL + '/produtos', { tags: { name: 'GET /produtos' } });
    check(response, { 'catálogo carregou': r => r.status === 200 });
    sleep(2);
}
`,
		"cenarios/checkout.js": `// Exemplo de fluxo; o modo demonstração não executa este arquivo.
import http from 'k6/http';
import { check, sleep } from 'k6';
export default function () {
    const cart = http.post(__ENV.BASE_URL + '/carrinho', { product_id: 1, quantity: 1 }, { tags: { name: 'POST /carrinho' } });
    check(cart, { 'produto adicionado': r => r.status < 400 });
    const order = http.post(__ENV.BASE_URL + '/pedidos', {}, { tags: { name: 'POST /pedidos' } });
    check(order, { 'pedido confirmado': r => r.status === 201 });
    sleep(3);
}
`,
		"codigo/lab-carga/montagem.json": `{"cenarios":["catalog","checkout"],"niveis":[5,20,50],"duracao":"1m","rampa_s":10,"seeder":"LabCargaSeeder","restaurar_banco":true,"aquecimento":"quente","cenario_aquecimento":"catalog","php":"8.4","ambiente":"padrao","banco":"mysql","banco_imagem":"mysql:8.4","redis":true,"worker":true,"workers":[{"filas":"default","cpu":"0.5","mem":"512m"}],"fpm_processos":16,"variaveis":{"DEMO_CUSTOMERS":"1000"},"metas":{"p95_ms":500,"erros_pct":1,"checks_pct":99}}`,
	}
	for name, content := range files {
		file := filepath.Join(l.UploadDir(u.ID), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			return err
		}
		u.Size += int64(len(content))
	}
	u.Detection = Detect(filepath.Join(l.UploadDir(u.ID), "codigo"), filepath.Join(l.UploadDir(u.ID), "cenarios"))
	return l.SaveUpload(u)
}

func (l *Lab) demoBranches(p *Project) []RepoBranch {
	branches := []RepoBranch{}
	if p.ID != "demo-store" {
		return branches
	}
	for _, name := range []string{"main", "before-optimization"} {
		v, _ := l.demoRef(p, name)
		branches = append(branches, RepoBranch{Name: name, Commit: v.Commit, Message: v.Message, Author: v.Author, Date: v.Date, Ready: true, Checked: true})
	}
	return branches
}

func (l *Lab) demoRef(p *Project, ref string) (*RefCheck, error) {
	if p.ID != "demo-store" {
		return nil, errors.New("o modo demonstração usa somente as referências locais da Loja Aurora")
	}
	id := "demo-upload"
	switch ref {
	case "main", demoCurrentCommit:
	case "before-optimization", demoBaselineCommit:
		id = "demo-upload-baseline"
	default:
		return nil, errors.New("referência não encontrada na demonstração; escolha main ou before-optimization")
	}
	u, err := l.LoadUpload(id)
	if err != nil {
		return nil, err
	}
	return &RefCheck{Commit: u.Commit, Message: u.Message, Author: "Ana Martins", Date: u.CreatedAt.Format(time.RFC3339), Scenarios: u.Detection.Scenarios, Setup: true, Seeder: true, Ready: true}, nil
}

func (l *Lab) demoEnvironment(e *Run) {
	e.Environment = map[string]string{
		"imagem": "Ambiente simulado — nenhum container iniciado", "php": e.Params.PHP,
		"banco": e.Params.DBName(), "opcache": "simulado", "fpm": strconv.Itoa(fpmProcesses(e.Params)),
		"host": "Máquina fictícia de demonstração", "cpus_host": "8", "memoria_host": "16 GiB (simulados)",
		"cpus_alvo": "2-5 (simulados)", "cpus_gerador": "6-7 (simulados)", "demonstracao": demoWarning,
	}
	e.Limits = runLimits(e, 2)
	delete(e.Limits, "worker")
	if !e.Params.Scheduler {
		delete(e.Limits, "agendador")
	}
	if !e.Params.Redis {
		delete(e.Limits, "redis")
	}
	e.Limits["web"] = [2]float64{parseCPU(e.Params.WebCPU) * 100, resourceBytes(e.Params.WebMem)}
	if e.Params.Redis {
		e.Limits["redis"] = [2]float64{parseCPU(e.Params.RedisCPU) * 100, resourceBytes(e.Params.RedisMem)}
	}
}

// executeDemo uses the real queue/log/events/terminal-state machinery. The entire
// requested plan takes about twelve seconds, regardless of the configured load.
func (l *Lab) executeDemo(ctx context.Context, e *Run, log io.Writer) error {
	fmt.Fprintln(log, "DEMONSTRAÇÃO — "+demoWarning)
	l.demoEnvironment(e)
	pause := 12 * time.Second / time.Duration(len(e.Steps))
	for i := range e.Steps {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		e.Steps[i].Status, e.Steps[i].StartedAt, e.Steps[i].Estimate = StepRunning, &now, max(1, int(pause.Seconds()))
		fmt.Fprintf(log, "\n==> %s %s (simulado)\n", now.Format("15:04:05"), e.Steps[i].Name)
		if err := l.Save(e); err != nil {
			return err
		}
		timer := time.NewTimer(pause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if i >= stepFirstRound && i < len(e.Steps)-1 {
			round := i - stepFirstRound
			name := e.Params.RoundScenarios()[round/len(e.Params.Levels)]
			level := e.Params.Levels[round%len(e.Params.Levels)]
			if err := l.writeDemoRound(ctx, e, name, level); err != nil {
				return err
			}
			n, err := readLevel(l.RunDir(e.ID), e.Params.RoundBase(name, level), level,
				float64(parseSeconds(e.Params.Duration)+e.Params.Ramp), e.Params.SteadyWindow(), e.Params.Targets, e.Limits, fpmProcesses(e.Params))
			if err != nil {
				return err
			}
			e.Steps[i].Round = summarizeLevel(n)
			e.Steps[i].Summary = fmt.Sprintf("Simulado: %d requisições · p95 %s · erros %s", n.Requests, fmtMs(n.P95), fmtPct(n.ErrorsPct))
		} else if i == len(e.Steps)-1 {
			if err := l.finishDemoReport(e); err != nil {
				return err
			}
			e.Steps[i].Summary = "Relatório simulado pronto; não representa medições de produção."
		} else {
			e.Steps[i].Summary = "Etapa simulada localmente; nenhum comando externo executado."
		}
		end := time.Now()
		e.Steps[i].Status, e.Steps[i].FinishedAt = StepOK, &end
		fmt.Fprintln(log, e.Steps[i].Summary)
		if err := l.Save(e); err != nil {
			return err
		}
	}
	return nil
}

func (l *Lab) demoResults(ctx context.Context, e *Run) error {
	i := stepFirstRound
	for _, name := range e.Params.RoundScenarios() {
		for _, level := range e.Params.Levels {
			if err := l.writeDemoRound(ctx, e, name, level); err != nil {
				return err
			}
			n, err := readLevel(l.RunDir(e.ID), e.Params.RoundBase(name, level), level,
				float64(parseSeconds(e.Params.Duration)+e.Params.Ramp), e.Params.SteadyWindow(), e.Params.Targets, e.Limits, fpmProcesses(e.Params))
			if err != nil {
				return err
			}
			e.Steps[i].Round = summarizeLevel(n)
			e.Steps[i].Summary = fmt.Sprintf("Simulado: p95 %s · erros %s", fmtMs(n.P95), fmtPct(n.ErrorsPct))
			i++
		}
	}
	return l.finishDemoReport(e)
}

func (l *Lab) finishDemoReport(e *Run) error {
	r, err := l.GenerateReport(e, 2)
	if err != nil {
		return err
	}
	e.Verdict = &r.Verdict
	return nil
}

// A few hundred deterministic points per round exercise the normal report parser
// and provide genuine downloadable gzip data, without a large synthetic timeline.
func (l *Lab) writeDemoRound(ctx context.Context, e *Run, scenario string, level int) error {
	base := e.Params.RoundBase(scenario, level)
	dir := l.RunDir(e.ID)
	baseline := e.Commit == demoBaselineCommit
	count := min(600, 60+level*12)
	latency := 75 + float64(level)*4
	errorEvery, queriesPerReq := 0, 4
	if baseline {
		latency = 70 + float64(level*level)*0.7
		count = min(count, 420)
		queriesPerReq = 32
		if level >= 20 {
			errorEvery = 25
		}
		if level >= 50 {
			errorEvery = 12
		}
	}
	if scenario == "checkout" {
		latency *= 1.2
	}
	duration := float64(parseSeconds(e.Params.Duration) + e.Params.Ramp)
	start := e.CreatedAt
	if e.StartedAt != nil {
		start = *e.StartedAt
	}
	f, err := os.Create(filepath.Join(dir, base+".json.gz"))
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	enc := json.NewEncoder(gz)
	// Metadata stays in the artifact even when downloaded without the dashboard.
	if err := enc.Encode(map[string]any{"type": "Demo", "aviso": demoWarning}); err != nil {
		gz.Close()
		f.Close()
		return err
	}
	writePoint := func(metric string, value float64, at string, tags map[string]string) error {
		pt := k6Point{Type: "Point", Metric: metric}
		pt.Data.Time, pt.Data.Value, pt.Data.Tags = at, value, tags
		return enc.Encode(pt)
	}
	writeErr := func() error {
		for i := range count {
			if err := ctx.Err(); err != nil {
				return err
			}
			endpoint, method, status := "GET /produtos", "GET", "200"
			if scenario == "checkout" || (scenario == MixedScenario || scenario == ArrivalsScenario) && i%2 == 0 {
				endpoint, method = "POST /carrinho", "POST"
				if i%3 == 0 {
					endpoint, status = "POST /pedidos", "201"
				}
			} else if i%3 == 0 {
				endpoint = "GET /produtos/{id}"
			}
			ok, check := "true", float64(1)
			if errorEvery > 0 && i%errorEvery == 0 {
				ok, check, status = "false", 0, "503"
			}
			tags := map[string]string{"name": endpoint, "method": method, "status": status, "expected_response": ok, "check": "fluxo concluído", "scenario": scenario}
			if e.Params.Arrivals() && e.Params.Situation == SituationOverload {
				tags["fase"] = OverloadPhases[min(2, i*3/count)]
			}
			at := start.Add(time.Duration(float64(i) * duration / float64(count) * float64(time.Second))).Format(time.RFC3339Nano)
			ms := latency * (0.65 + float64((i*17)%100)/150)
			if tags["fase"] == "sobrecarga" {
				ms *= 2
			}
			for _, point := range []struct {
				metric string
				value  float64
			}{
				{"http_req_duration", ms}, {"http_req_blocked", 2 + float64(i%4)}, {"checks", check}, {"iterations", 1},
			} {
				if err := writePoint(point.metric, point.value, at, tags); err != nil {
					return err
				}
			}
		}
		return nil
	}()
	gzErr, closeErr := gz.Close(), f.Close()
	if writeErr != nil {
		return writeErr
	}
	if gzErr != nil {
		return gzErr
	}
	if closeErr != nil {
		return closeErr
	}
	cpuRatio := min(0.65, 0.15+float64(level)/120)
	queue := 0
	if baseline && level >= 20 {
		cpuRatio, queue = 0.94, level/2
	}
	var stats strings.Builder
	stats.WriteString("timestamp,servico,cpu_perc,mem_usage\n")
	for service, limit := range e.Limits {
		for i := range 3 {
			ratio := cpuRatio
			if service != "app" && service != "db" {
				ratio = 0.12
			}
			fmt.Fprintf(&stats, "%d,%s,%.2f,%.0fMiB\n", start.Unix()+int64(i*10), service, limit[0]*ratio, limit[1]/(1<<20)*0.55)
		}
	}
	active := min(fpmProcesses(e.Params), max(1, level/4))
	if queue > 0 {
		active = fpmProcesses(e.Params)
	}
	fpm := fmt.Sprintf("{\"active processes\":%d,\"listen queue\":0,\"max children reached\":0}\n{\"active processes\":%d,\"listen queue\":%d,\"max children reached\":%d}\n", active, active, queue, queue)
	query := "select * from products where id in (?)"
	rows := 4
	if baseline {
		query, rows = "select * from products where category_id = ? order by name", 20000
	}
	files := map[string]string{
		base + "-k6-saida.json": `{"sucesso":true,"simulado":true}`,
		base + "-resumo.json":   fmt.Sprintf(`{"requisicoes":%d,"req_s":%f,"simulado":true}`, count, float64(count)/duration),
		base + "-stats.csv":     stats.String(),
		base + "-fpm.jsonl":     fpm,
		base + "-queries.tsv":   fmt.Sprintf("# total=%d\ntotal_s\texecucoes\tmedia_ms\tlinhas\tquery\n%.2f\t%d\t1\t%d\t%s\n", count*queriesPerReq, float64(count*queriesPerReq)*0.002, count*queriesPerReq, rows, query),
		base + "-container.txt": "oom_killed=false restarts=0\n",
	}
	if e.Params.Worker {
		files[base+"-filas.tsv"] = "fila\tpendentes\ndefault\t0\n# falhos=0\n"
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}
