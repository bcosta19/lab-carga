package lab

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/bcosta19/lab-carga"
	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/database"
)

// Config holds the lab configuration (lab.json in root, optional).
type Config struct {
	// CPU cores for the tested environment and the load generator, in --cpuset-cpus format.
	// Kept separate so neither steals CPU from the other and numbers remain comparable.
	TargetCPUs    string `json:"cpus_alvo"`
	GeneratorCPUs string `json:"cpus_gerador"`
	K6Image       string `json:"k6_imagem"`
	K6Memory      string `json:"k6_memoria"`
	// Extra k6 HTML export is opt-in; the lab report uses the raw JSON output.
	K6HTML bool `json:"k6_html"`
	// Host port (127.0.0.1 only) for the tested application's health check.
	AppPort int `json:"porta_app"`
	// Local port for the k6 generator REST API.
	K6APIPort int `json:"porta_k6_api"`
	// Outbound proxy for builds (composer, npm), if required by the network.
	Proxy string `json:"proxy"`
	// Maximum uploaded .zip size, in MB.
	MaxZipMB int64         `json:"limite_zip_mb"`
	Backup   backup.Config `json:"backup"`
}

type Lab struct {
	// OnRunFinished, when set, is called after a queued run ends (done, failed or canceled).
	OnRunFinished func(*Run)

	Root string
	// Demo is runtime-only: all workloads and repository references are simulated.
	Demo       bool `json:"-"`
	Config     Config
	DB         *database.DB
	dataDir    string
	runtimeDir string // runtime/ extracted from binary: default Dockerfile and lab.js
	// Short hash of default environment files (runtime/laravel), part of the image cache key.
	runtimeVersion string

	mu       sync.Mutex
	queue    []string
	signal   chan struct{}
	current  *activeRun
	drainers int
	// frozenFor names the operation (state migration, update) that refuses new runs; "" when none.
	frozenFor string
	// Run state changes broadcast to open dashboard pages (live.go).
	events eventHub

	// Repository projects (repository.go).
	projectsMu   sync.Mutex
	syncing      string
	syncRequests chan syncRequest
	syncMu       sync.RWMutex // pauses the whole sync operation during export
	reposMu      sync.Mutex
	branchCache  map[string]branchCache
	// Verified commits per project ("<id> <commit>" → has scenarios), shown in the branch list.
	refChecks map[string]bool

	// validateScenario loads the scenario in k6 (k6 inspect); swapped in tests.
	validateScenario func(scenDir, name string) error
}

type activeRun struct {
	id       string
	cancel   func()
	canceled bool
}

// DataDir returns the lab data directory (root/dados).
func (l *Lab) DataDir() string { return l.dataDir }

// Close closes the underlying database connection.
func (l *Lab) Close() error { return l.DB.Close() }

// Open is an alias for LoadLab.
func Open(root string) (*Lab, error) { return LoadLab(root) }

func LoadLab(root string) (*Lab, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	lab := &Lab{Root: root, dataDir: filepath.Join(root, "dados"), signal: make(chan struct{}, 1), syncRequests: make(chan syncRequest, 32)}
	lab.Config.Backup = backup.Default()

	if b, err := os.ReadFile(filepath.Join(root, "lab.json")); err == nil {
		if err := json.Unmarshal(b, &lab.Config); err != nil {
			return nil, fmt.Errorf("lab.json: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	target, generator := splitCPUs(runtime.NumCPU())
	setDefault(&lab.Config.TargetCPUs, target)
	setDefault(&lab.Config.GeneratorCPUs, generator)
	setDefault(&lab.Config.K6Image, "grafana/k6:1.4.2")
	setDefault(&lab.Config.K6Memory, "1g")
	if lab.Config.AppPort == 0 {
		lab.Config.AppPort = 18600
	}
	if lab.Config.K6APIPort == 0 {
		lab.Config.K6APIPort = 18665
	}
	if lab.Config.MaxZipMB == 0 {
		lab.Config.MaxZipMB = 500
	}

	lab.DB, err = database.Open(root)
	if err != nil {
		return nil, err
	}
	for _, d := range []string{"envios", "execucoes", "trabalho", "projetos"} {
		if err := os.MkdirAll(filepath.Join(lab.dataDir, d), 0o755); err != nil {
			lab.DB.Close()
			return nil, err
		}
	}
	lab.runtimeDir = filepath.Join(lab.dataDir, "runtime")
	lab.validateScenario = lab.inspectScenario
	if err := lab.extractRuntime(); err != nil {
		lab.DB.Close()
		return nil, err
	}
	if err := lab.backfillConditions(); err != nil {
		lab.DB.Close()
		return nil, err
	}
	return lab, nil
}

// extractRuntime writes the embedded files from the binary to dados/runtime so
// docker build and k6 can read them from disk. Rewritten on every startup to match the binary version.
func (l *Lab) extractRuntime() error {
	os.RemoveAll(l.runtimeDir)
	h := sha256.New()
	defer func() { l.runtimeVersion = hex.EncodeToString(h.Sum(nil))[:6] }()
	return walkEmbed("runtime", func(path string, data []byte) error {
		if strings.HasPrefix(path, "runtime/laravel/") {
			h.Write([]byte(path))
			h.Write(data)
		}
		dest := filepath.Join(l.dataDir, path)
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(path, ".sh") {
			mode = 0o755
		}
		return os.WriteFile(dest, data, mode)
	})
}

func walkEmbed(dir string, fn func(string, []byte) error) error {
	entries, err := labcarga.Runtime.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		path := dir + "/" + e.Name()
		if e.IsDir() {
			if err := walkEmbed(path, fn); err != nil {
				return err
			}
			continue
		}
		b, err := labcarga.Runtime.ReadFile(path)
		if err != nil {
			return err
		}
		if err := fn(path, b); err != nil {
			return err
		}
	}
	return nil
}

// splitCPUs reserves the first 2 logical cores for the OS, dashboard, and Docker,
// the last 2 for k6, and the middle cores for the tested environment.
func splitCPUs(n int) (target, generator string) {
	switch {
	case n >= 6:
		return fmt.Sprintf("2-%d", n-3), fmt.Sprintf("%d-%d", n-2, n-1)
	case n >= 3:
		return fmt.Sprintf("0-%d", n-2), fmt.Sprintf("%d", n-1)
	default:
		return "0", "0"
	}
}

// CountCPUs counts the cores in a cpuset-formatted list ("2-9", "0,4-5").
func CountCPUs(list string) int {
	n := 0
	for _, part := range strings.Split(list, ",") {
		var a, b int
		if c, _ := fmt.Sscanf(part, "%d-%d", &a, &b); c == 2 {
			n += b - a + 1
		} else if c == 1 {
			n++
		}
	}
	return max(n, 1)
}

func setDefault(field *string, value string) {
	if *field == "" {
		*field = value
	}
}

// readEnv reads a KEY=value file (comments starting with #, optional surrounding quotes).
func readEnv(file string) (map[string]string, []string, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return parseEnv(f)
}

// parseEnv parses KEY=value lines; see readEnv.
func parseEnv(r io.Reader) (map[string]string, []string, error) {
	env := map[string]string{}
	var order []string
	s := bufio.NewScanner(r)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		if _, exists := env[k]; !exists {
			order = append(order, k)
		}
		env[k] = v
	}
	return env, order, s.Err()
}

var varRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// envsubst replaces $VAR and ${VAR} like GNU gettext envsubst (missing variables become empty).
func envsubst(text string, env map[string]string) string {
	return varRef.ReplaceAllStringFunc(text, func(m string) string {
		g := varRef.FindStringSubmatch(m)
		return env[g[1]+g[2]]
	})
}
