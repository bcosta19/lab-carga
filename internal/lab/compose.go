package lab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ComposeInfo is the project compose as the lab understood it: the role of
// each service and the suggestions for entry (who receives requests) and artisan.
type ComposeInfo struct {
	File       string           `json:"arquivo"`
	Services   []ComposeService `json:"servicos"`
	Entry      string           `json:"entrada"`
	EntryPort  int              `json:"porta_entrada"`
	Artisan    string           `json:"artisan"`
	DB         string           `json:"banco,omitempty"`
	DBImage    string           `json:"banco_imagem,omitempty"`
	Redis      string           `json:"redis,omitempty"`
	RedisImage string           `json:"redis_imagem,omitempty"`
	Error      string           `json:"erro,omitempty"`
	Warnings   []string         `json:"avisos,omitempty"`
}

type ComposeService struct {
	Name  string `json:"nome"`
	Image string `json:"imagem,omitempty"`
	Build bool   `json:"build,omitempty"`
	Ports []int  `json:"portas,omitempty"`
	// db, redis, worker, agendador or empty (application, web server or auxiliary).
	Role    string `json:"papel,omitempty"`
	Command string `json:"comando,omitempty"`
}

func (c *ComposeInfo) Service(name string) *ComposeService {
	if c == nil || name == "" {
		return nil
	}
	for i := range c.Services {
		if c.Services[i].Name == name {
			return &c.Services[i]
		}
	}
	return nil
}

// Candidates are the services that can be the entry or the artisan (neither DB nor Redis).
func (c *ComposeInfo) Candidates() []ComposeService {
	var l []ComposeService
	for _, s := range c.Services {
		if s.Role != "db" && s.Role != "redis" {
			l = append(l, s)
		}
	}
	return l
}

var composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

func composeFile(codeDir string) string {
	for _, n := range composeNames {
		if _, err := os.Stat(filepath.Join(codeDir, n)); err == nil {
			return n
		}
	}
	return ""
}

// analyzeCompose reads the project compose using docker compose itself (which resolves
// extends, anchors, env_file and interpolation), in a copy of the code with a .env
// taken from .env.example: the developer's .env does not come in the upload.
func analyzeCompose(codeDir string) *ComposeInfo {
	file := composeFile(codeDir)
	if file == "" {
		return nil
	}
	info := &ComposeInfo{File: file}
	tmp, err := os.MkdirTemp("", "lab-compose-")
	if err != nil {
		info.Error = err.Error()
		return info
	}
	defer os.RemoveAll(tmp)
	if err := mirrorDir(codeDir, tmp); err != nil {
		info.Error = err.Error()
		return info
	}
	example, _ := os.ReadFile(filepath.Join(codeDir, ".env.example"))
	writeUnlinked(filepath.Join(tmp, ".env"), example)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg, _, err := composeConfig(ctx, tmp, file)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	classifyCompose(cfg, tmp, info)
	return info
}

var (
	reMissingEnvFile = regexp.MustCompile(`env file (\S+) not found`)
	reEmptyField     = regexp.MustCompile(`services\.[^.\s]+\.([a-z_]+) '' does not match`)
	reVarRef         = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)
)

// fillMissingVars gives a neutral value (lab-<name>) to value-less variables used
// in the given fields: empty container_name: ${SERVICO} invalidates the compose, and the
// deploy value (server .env) does not come in the upload. container_name is removed later.
func fillMissingVars(dir, file string, fields ...string) bool {
	text, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return false
	}
	env, _, _ := readEnv(filepath.Join(dir, ".env"))
	var added []string
	for _, line := range strings.Split(string(text), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !slices.Contains(fields, key) {
			continue
		}
		for _, m := range reVarRef.FindAllStringSubmatch(val, -1) {
			if _, exists := env[m[1]]; !exists && !slices.Contains(added, m[1]) {
				added = append(added, m[1])
			}
		}
	}
	if len(added) == 0 {
		return false
	}
	f, err := os.OpenFile(filepath.Join(dir, ".env"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	for _, v := range added {
		fmt.Fprintf(f, "\n%s=lab-%s", v, strings.ToLower(strings.ReplaceAll(v, "_", "-")))
	}
	f.WriteString("\n")
	return true
}

// composeConfig runs "docker compose config" and returns the normalized model. Missing
// env_file (ignored in the upload, like .env.production) becomes an empty file.
func composeConfig(ctx context.Context, dir, file string) (map[string]any, []string, error) {
	var created []string
	fillMissingVars(dir, file, "container_name", "hostname")
	for attempt := 0; attempt < 10; attempt++ {
		cmd := exec.CommandContext(ctx, "docker", "compose", "-p", composeProject, "-f", filepath.Join(dir, file), "config", "--format", "json")
		cmd.Dir = dir
		// Without dashboard variables: interpolation uses only the project .env.
		cmd.Env = minimalEnv()
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(errOut.String())
			if m := reMissingEnvFile.FindStringSubmatch(msg); m != nil {
				path := strings.TrimSuffix(m[1], ":")
				if rel, err := filepath.Rel(dir, path); err == nil && !strings.HasPrefix(rel, "..") {
					os.MkdirAll(filepath.Dir(path), 0o755)
					if os.WriteFile(path, nil, 0o600) == nil {
						created = append(created, rel)
						continue
					}
				}
			}
			if m := reEmptyField.FindStringSubmatch(msg); m != nil && fillMissingVars(dir, file, m[1]) {
				continue
			}
			if msg == "" {
				msg = err.Error()
			}
			return nil, created, fmt.Errorf("docker compose config: %s", lastLine(msg))
		}
		var cfg map[string]any
		if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
			return nil, created, fmt.Errorf("docker compose config: %w", err)
		}
		return cfg, created, nil
	}
	return nil, created, errors.New("docker compose config: env_file demais faltando")
}

func minimalEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "PATH" || k == "HOME" || k == "XDG_RUNTIME_DIR" || strings.HasPrefix(k, "DOCKER_") {
			env = append(env, kv)
		}
	}
	return env
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return truncate(strings.TrimSpace(lines[len(lines)-1]), 300)
}

// mirrorDir replicates the tree using hard links (fast and zero disk usage), copying
// when linking is not possible (different filesystem).
func mirrorDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if os.Link(p, target) == nil {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
}

// writeUnlinked writes to a mirror without modifying the original: if the file is a hard
// link to the upload code, it is unlinked first.
func writeUnlinked(file string, content []byte) error {
	os.Remove(file)
	return os.WriteFile(file, content, 0o600)
}

func configServices(cfg map[string]any) map[string]map[string]any {
	r := map[string]map[string]any{}
	if s, ok := cfg["services"].(map[string]any); ok {
		for name, v := range s {
			if m, ok := v.(map[string]any); ok {
				r[name] = m
			}
		}
	}
	return r
}

func commandText(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		parts := make([]string, 0, len(c))
		for _, p := range c {
			parts = append(parts, fmt.Sprint(p))
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func targetPorts(s map[string]any) []int {
	var ports []int
	if l, ok := s["ports"].([]any); ok {
		for _, p := range l {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["target"].(float64); ok {
					ports = append(ports, int(t))
				}
			}
		}
	}
	if l, ok := s["expose"].([]any); ok {
		for _, p := range l {
			if n, err := strconv.Atoi(strings.Split(fmt.Sprint(p), "/")[0]); err == nil {
				ports = append(ports, n)
			}
		}
	}
	return ports
}

func composeRole(image, command string) string {
	switch {
	case engineFromImage(image) != "":
		return "db"
	case isRedis(image):
		return "redis"
	case strings.Contains(command, "queue:work") || strings.Contains(command, "queue:listen") || strings.Contains(command, "horizon"):
		return "worker"
	case strings.Contains(command, "schedule:work") || strings.Contains(command, "schedule:run"):
		return "agendador"
	}
	return ""
}

// classifyCompose assigns a role to each service and selects the entry and the artisan.
// dir is the project folder, used to recognize the root build and mounted code.
func classifyCompose(cfg map[string]any, dir string, info *ComposeInfo) {
	services := configServices(cfg)
	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Strings(names)
	entryScore, artisanScore := -1, -1
	mountsCode := false
	for _, name := range names {
		s := services[name]
		img, _ := s["image"].(string)
		build, hasBuild := s["build"].(map[string]any)
		cmd := commandText(s["command"]) + " " + commandText(s["entrypoint"])
		sc := ComposeService{Name: name, Image: img, Build: hasBuild, Ports: targetPorts(s), Command: strings.TrimSpace(cmd)}
		sc.Role = composeRole(img, cmd)
		switch sc.Role {
		case "db":
			if info.DB == "" {
				info.DB, info.DBImage = name, img
			}
		case "redis":
			if info.Redis == "" {
				info.Redis, info.RedisImage = name, img
			}
		case "":
			score := 0
			if len(sc.Ports) > 0 {
				score += 10
			}
			if slices.Contains([]string{"web", "nginx", "http", "caddy", "proxy", "laravel.test", "app"}, name) {
				score += 5
			}
			if strings.Contains(img, "nginx") || strings.Contains(img, "caddy") || strings.Contains(img, "httpd") {
				score += 3
			}
			if score > entryScore {
				entryScore, info.Entry = score, name
				info.EntryPort = preferredPort(sc.Ports)
			}
			score = 0
			if hasBuild {
				score += 4
				if ctxBuild, _ := build["context"].(string); filepath.Clean(ctxBuild) == filepath.Clean(dir) {
					score += 6
				}
			}
			if slices.Contains([]string{"app", "php", "php-fpm", "laravel", "laravel.test", "api", "backend"}, name) {
				score += 5
			}
			if strings.Contains(img, "php") || strings.Contains(img, "laravel") || strings.Contains(img, "frankenphp") {
				score += 3
			}
			if strings.Contains(img, "nginx") || strings.Contains(img, "caddy") {
				score -= 8
			}
			if score > artisanScore {
				artisanScore, info.Artisan = score, name
			}
		}
		if vols, ok := s["volumes"].([]any); ok && sc.Role != "db" {
			for _, v := range vols {
				if m, ok := v.(map[string]any); ok && m["type"] == "bind" && filepath.Clean(fmt.Sprint(m["source"])) == filepath.Clean(dir) {
					mountsCode = true
				}
			}
		}
		if strings.Contains(img, "sail-") {
			info.Warnings = append(info.Warnings, "Este compose parece ser o do Laravel Sail, feito para desenvolvimento: para medir desempenho, prefira o ambiente padrão ou um compose de produção.")
		}
		info.Services = append(info.Services, sc)
	}
	if info.EntryPort == 0 {
		info.EntryPort = 80
	}
	if mountsCode {
		info.Warnings = append(info.Warnings, "O compose monta a pasta do projeto dentro do container (modo desenvolvimento). O envio não traz vendor/ nem node_modules/: a imagem precisa instalá-los em outro caminho, ou a aplicação não sobe.")
	}
	if info.DB == "" {
		info.Warnings = append(info.Warnings, "O compose não tem serviço de banco: o laboratório adiciona a peça de banco escolhida (serviço db).")
	}
	if info.Entry == "" {
		info.Error = "nenhum serviço da aplicação encontrado no compose (só banco, Redis ou workers)"
	}
}

func preferredPort(ports []int) int {
	for _, p := range []int{80, 8080, 8000, 443, 8443} {
		if slices.Contains(ports, p) {
			return p
		}
	}
	if len(ports) > 0 {
		return ports[0]
	}
	return 0
}

// composeLab is the project compose adapted for measurement.
type composeLab struct {
	Doc        map[string]any
	Labels     map[string]string // service → label in metrics (app, web, db, redis, worker-...)
	Roles      map[string]string // role (app, web, db, redis) → service
	Background []string          // workers and scheduler: started after migrations
	Limits     map[string][2]float64
	Network    string // network that k6 joins to reach the entry
}

type composeOptions struct {
	CPUSet   string
	HostPort int
	Env      map[string]string // application variables (override compose ones)
	IniFile  string            // extra php.ini, mounted into PHP services
	// Apache .conf (processes, KeepAlive), mounted into entry and artisan.
	ApacheFile string
}

// transformCompose replaces the project's DB and Redis with the lab parts,
// limits CPU and memory of each service, pins everything to the environment cores, strips
// host ports (only the entry stays on 127.0.0.1) and enables or disables workers and Redis.
func transformCompose(cfg map[string]any, p Params, o composeOptions) (*composeLab, error) {
	services := configServices(cfg)
	if services[p.ComposeEntry] == nil || services[p.ComposeArtisan] == nil {
		return nil, fmt.Errorf("os serviços %q e %q precisam existir no compose", p.ComposeEntry, p.ComposeArtisan)
	}
	r := &composeLab{Labels: map[string]string{}, Roles: map[string]string{}, Limits: map[string][2]float64{}}
	setLimit := func(label, cpu, mem string) {
		r.Limits[label] = [2]float64{parseCPU(cpu) * 100, resourceBytes(mem)}
	}
	removeService := func(name string) {
		delete(services, name)
		for _, s := range services {
			if dep, ok := s["depends_on"].(map[string]any); ok {
				delete(dep, name)
			}
			if links, ok := s["links"].([]any); ok {
				s["links"] = slices.DeleteFunc(links, func(l any) bool { return strings.Split(fmt.Sprint(l), ":")[0] == name })
			}
		}
	}
	env := map[string]any{}
	for k, v := range o.Env {
		env[k] = strings.ReplaceAll(v, "$", "$$") // compose interpolates $ in the file
	}
	// zzz: loads after the image's .ini files (zz-lab.ini in default environment, custom.ini...).
	ini := map[string]any{"type": "bind", "source": o.IniFile, "target": "/usr/local/etc/php/conf.d/zzz-lab-pecas.ini", "read_only": true}
	withApp := map[string]bool{} // services running the application: depend on DB
	applyApp := func(name string) {
		s := services[name]
		withApp[name] = true
		amb, _ := s["environment"].(map[string]any)
		if amb == nil {
			amb = map[string]any{}
		}
		for k, v := range env {
			amb[k] = v
		}
		s["environment"] = amb
		if o.IniFile != "" {
			vols, _ := s["volumes"].([]any)
			s["volumes"] = append(vols, ini)
		}
	}
	mountApache := func(s map[string]any) {
		if o.ApacheFile != "" {
			vols, _ := s["volumes"].([]any)
			s["volumes"] = append(vols, map[string]any{"type": "bind", "source": o.ApacheFile, "target": apacheDest, "read_only": true})
		}
	}
	serviceNetworks := func(s map[string]any) map[string]any {
		n := map[string]any{}
		if m, ok := s["networks"].(map[string]any); ok {
			for k := range m {
				n[k] = nil
			}
		}
		return n
	}
	replaceService := func(name string, next service) {
		old := services[name]
		if rd := serviceNetworks(old); len(rd) > 0 {
			next["networks"] = rd
		}
		// Developer init scripts (extensions, schemas) remain in effect.
		if vols, ok := old["volumes"].([]any); ok {
			var keep []any
			for _, v := range vols {
				if m, ok := v.(map[string]any); ok && strings.HasPrefix(fmt.Sprint(m["target"]), "/docker-entrypoint-initdb.d") {
					keep = append(keep, v)
				}
			}
			if keep != nil {
				next["volumes"] = keep
			}
		}
		services[name] = next
	}

	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		s := services[name]
		img, _ := s["image"].(string)
		role := composeRole(img, commandText(s["command"])+" "+commandText(s["entrypoint"]))
		if name == p.ComposeEntry || name == p.ComposeArtisan {
			role = ""
		}
		delete(s, "container_name") // fixed names would collide across runs
		delete(s, "ports")
		delete(s, "logging") // lab log reads "docker compose logs"
		switch role {
		case "db":
			if r.Roles["db"] != "" {
				removeService(name) // single DB: the one the lab measures and restores
				continue
			}
			replaceService(name, p.dbService())
			applyLimits(services[name], p.DBCPU, p.DBMem, o.CPUSet)
			r.Roles["db"], r.Labels[name] = name, "db"
			setLimit("db", p.DBCPU, p.DBMem)
		case "redis":
			if !p.Redis || r.Roles["redis"] != "" {
				removeService(name)
				continue
			}
			replaceService(name, p.redisService())
			applyLimits(services[name], p.RedisCPU, p.RedisMem, o.CPUSet)
			r.Roles["redis"], r.Labels[name] = name, "redis"
			setLimit("redis", p.RedisCPU, p.RedisMem)
		case "worker", "agendador":
			if (role == "worker" && !p.Worker) || (role == "agendador" && !p.Scheduler) {
				removeService(name)
				continue
			}
			cpu, mem := composeLimits(s)
			if cpu == "" {
				cpu, mem = "0.5", "512m"
				if role == "agendador" {
					cpu, mem = "0.25", "256m"
				}
			}
			label := role
			if role == "worker" {
				label = "worker-" + strings.TrimPrefix(strings.TrimPrefix(name, "worker"), "-")
				if label == "worker-" {
					label = "worker-" + name
				}
			}
			applyApp(name)
			applyLimits(s, cpu, mem, o.CPUSet)
			// php:*-apache images stop with SIGWINCH, which queue:work ignores: stop
			// would wait the full timeout before each DB restoration.
			s["stop_signal"] = "SIGTERM"
			r.Labels[name] = label
			r.Background = append(r.Background, name)
			setLimit(label, cpu, mem)
		default:
			switch name {
			case p.ComposeArtisan:
				applyApp(name)
				mountApache(s)
				applyLimits(s, p.AppCPU, p.AppMem, o.CPUSet)
				r.Roles["app"], r.Labels[name] = name, "app"
				setLimit("app", p.AppCPU, p.AppMem)
			case p.ComposeEntry:
				applyApp(name)
				mountApache(s)
				applyLimits(s, p.WebCPU, p.WebMem, o.CPUSet)
				r.Roles["web"], r.Labels[name] = name, "web"
				setLimit("web", p.WebCPU, p.WebMem)
			default:
				// Auxiliaries (mailpit, meilisearch...): kept, pinned to the same cores.
				if _, hasBuild := s["build"]; hasBuild {
					applyApp(name)
				}
				s["cpuset"] = o.CPUSet
				r.Labels[name] = name
			}
		}
	}
	if p.ComposeEntry == p.ComposeArtisan {
		r.Roles["web"] = p.ComposeEntry
	}
	services[p.ComposeEntry]["ports"] = []any{map[string]any{
		"target": p.AppPort, "published": strconv.Itoa(o.HostPort), "host_ip": "127.0.0.1", "protocol": "tcp"}}

	// Parts missing from the compose: added by the lab on the artisan network.
	addService := func(name, role string, s service, cpu, mem string) {
		if rd := serviceNetworks(services[p.ComposeArtisan]); len(rd) > 0 {
			s["networks"] = rd
		}
		applyLimits(s, cpu, mem, o.CPUSet)
		services[name] = s
		r.Roles[role], r.Labels[name] = name, role
		setLimit(role, cpu, mem)
	}
	if r.Roles["db"] == "" {
		if services["db"] != nil {
			return nil, errors.New("o compose tem um serviço chamado db que não é banco de dados; renomeie-o para o laboratório adicionar o banco")
		}
		addService("db", "db", p.dbService(), p.DBCPU, p.DBMem)
	}
	if p.Redis && r.Roles["redis"] == "" {
		if services["redis"] != nil {
			return nil, errors.New("o compose tem um serviço chamado redis que não é Redis")
		}
		addService("redis", "redis", p.redisService(), p.RedisCPU, p.RedisMem)
	}
	// Services running the application wait for DB and Redis to be healthy, not just started.
	for name, s := range services {
		if name == r.Roles["db"] || name == r.Roles["redis"] {
			delete(s, "depends_on")
			continue
		}
		if !withApp[name] {
			continue
		}
		dep, _ := s["depends_on"].(map[string]any)
		if dep == nil {
			dep = map[string]any{}
		}
		for _, role := range []string{"db", "redis"} {
			if target := r.Roles[role]; target != "" {
				dep[target] = map[string]any{"condition": "service_healthy", "required": true}
			}
		}
		s["depends_on"] = dep
	}

	doc := map[string]any{}
	for k, v := range cfg {
		doc[k] = v
	}
	// Volumes and networks stay in the lab project: fixed (or external) names from
	// deploy would survive "down -v" or might not even exist on this machine.
	for _, key := range []string{"volumes", "networks"} {
		if m, ok := cfg[key].(map[string]any); ok {
			for _, v := range m {
				if d, ok := v.(map[string]any); ok {
					delete(d, "name")
					delete(d, "external")
				}
			}
		}
	}
	sv := map[string]any{}
	for k, v := range services {
		sv[k] = v
	}
	doc["services"] = sv
	r.Doc = doc
	r.Network = composeProject + "_default"
	if rd := serviceNetworks(services[p.ComposeEntry]); len(rd) > 0 {
		keys := make([]string, 0, len(rd))
		for k := range rd {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		r.Network = composeProject + "_" + keys[0]
	}
	return r, nil
}

// composeLimits reads the limits that the compose itself assigns to a service.
func composeLimits(s map[string]any) (cpu, mem string) {
	if v, ok := s["cpus"]; ok {
		cpu = fmt.Sprint(v)
	}
	if v, ok := s["mem_limit"]; ok {
		mem = composeMemory(v)
	}
	if d, ok := s["deploy"].(map[string]any); ok {
		if rs, ok := d["resources"].(map[string]any); ok {
			if l, ok := rs["limits"].(map[string]any); ok {
				if v, ok := l["cpus"]; ok {
					cpu = fmt.Sprint(v)
				}
				if v, ok := l["memory"]; ok {
					mem = composeMemory(v)
				}
			}
		}
	}
	if cpu != "" && mem == "" {
		mem = "512m"
	}
	if cpu == "" && mem != "" {
		cpu = "0.5"
	}
	return cpu, mem
}

// composeMemory converts the normalized value (bytes, as string) to "256m".
func composeMemory(v any) string {
	s := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		return fmt.Sprintf("%dm", max(int(n)>>20, 6))
	}
	if memResource.MatchString(s) {
		return s
	}
	return "512m"
}

// writeJSON writes the lab compose (JSON is valid YAML for docker compose).
func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, b, 0o644)
}

// prepareProjectCompose builds the environment from the project compose: mirrors the
// code, generates the .env (the common env_file for Laravel composes) and adapts the services.
func (c *runRunner) prepareProjectCompose(ctx context.Context) error {
	info := c.upload.Detection.Compose
	if info == nil {
		return errors.New("o projeto não tem compose.yaml")
	}
	project := filepath.Join(c.workDir, "projeto")
	if err := mirrorDir(c.codeDir, project); err != nil {
		return err
	}
	// First pass (with .env.example) just to find the DB and Redis service names,
	// which go into the application's DB_HOST and REDIS_HOST.
	example, _ := os.ReadFile(filepath.Join(c.codeDir, ".env.example"))
	writeUnlinked(filepath.Join(project, ".env"), example)
	cfg, created, err := composeConfig(ctx, project, info.File)
	if err != nil {
		return fmt.Errorf("o compose do projeto não pôde ser lido: %w", err)
	}
	current := &ComposeInfo{}
	classifyCompose(cfg, project, current)
	c.roles = map[string]string{"app": c.p.ComposeArtisan, "web": c.p.ComposeEntry, "db": "db", "redis": "redis"}
	if current.DB != "" {
		c.roles["db"] = current.DB
	}
	if current.Redis != "" {
		c.roles["redis"] = current.Redis
	}
	scheme := "http"
	if c.p.HTTPS {
		scheme = "https"
	}
	c.baseURL = fmt.Sprintf("%s://%s:%d", scheme, c.p.ComposeEntry, c.p.AppPort)
	c.healthURL = fmt.Sprintf("%s://127.0.0.1:%d", scheme, c.lab.Config.AppPort)

	vars, err := c.writeAppEnv()
	if err != nil {
		return err
	}
	content, _ := os.ReadFile(filepath.Join(c.workDir, "app.env"))
	if err := writeUnlinked(filepath.Join(project, ".env"), content); err != nil {
		return err
	}
	cfg, created, err = composeConfig(ctx, project, info.File)
	if err != nil {
		return fmt.Errorf("o compose do projeto não pôde ser lido: %w", err)
	}
	if len(created) > 0 {
		fmt.Fprintf(c.log, "aviso: env_file ausente no envio, criado vazio: %s\n", strings.Join(created, ", "))
	}
	ini, err := c.writeIni()
	if err != nil {
		return err
	}
	apache, err := c.writeApache()
	if err != nil {
		return err
	}
	lab, err := transformCompose(cfg, c.p, composeOptions{
		CPUSet: c.lab.Config.TargetCPUs, HostPort: c.lab.Config.AppPort, Env: vars, IniFile: ini, ApacheFile: apache})
	if err != nil {
		return err
	}
	c.labels, c.roles, c.background, c.network = lab.Labels, lab.Roles, lab.Background, lab.Network
	c.mainServices = nil
	for name := range lab.Labels {
		if !slices.Contains(lab.Background, name) {
			c.mainServices = append(c.mainServices, name)
		}
	}
	sort.Strings(c.mainServices)
	c.e.Limits = lab.Limits
	file := filepath.Join(c.workDir, "compose.json")
	if err := writeJSON(file, lab.Doc); err != nil {
		return err
	}
	c.composeArgs = []string{"compose", "-p", composeProject, "-f", file}
	var services []string
	for name, label := range lab.Labels {
		services = append(services, name+"→"+label)
	}
	sort.Strings(services)
	fmt.Fprintf(c.log, "compose do projeto (%s): %s\n", info.File, strings.Join(services, ", "))
	return nil
}

// buildCompose runs the build of the project compose services (Docker layer cache).
func (c *runRunner) buildCompose(ctx context.Context) error {
	if err := c.prepareProjectCompose(ctx); err != nil {
		return err
	}
	c.stepMsg("Construindo os serviços do %s", c.upload.Detection.Compose.File)
	args := c.compose("build")
	if c.lab.Config.Proxy != "" {
		for _, k := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"} {
			args = append(args, "--build-arg", k+"="+c.lab.Config.Proxy)
		}
	}
	if err := c.runCmd(ctx, "docker", args...); err != nil {
		return fmt.Errorf("o build do compose do projeto falhou: %w (veja o log)", err)
	}
	c.summarizeStep("Serviços construídos com o %s (as camadas que não mudaram vêm do cache)", c.upload.Detection.Compose.File)
	return nil
}
