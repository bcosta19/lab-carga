package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bcosta19/lab-carga/internal/lab"
)

const (
	cmdTimeout        = 15 * time.Second
	minDockerVersion  = "24.0.0"
	minComposeVersion = "2.24.0"
	minMemory         = 8 << 30  // 8 GiB: below this a warning is shown
	minDisk           = 2 << 30  // 2 GiB: below this is a failure
	recommendedDisk   = 20 << 30 // 20 GiB: below this is a warning
)

var (
	versionRegex = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)
	fullIDRegex  = regexp.MustCompile(`[0-9a-f]{64}`)
	shortIDRegex = regexp.MustCompile(`^[0-9a-f]{12}$`)
)

// runCmd executes a command with a timeout and returns stdout; on error it returns the first line of stderr.
func runCmd(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), errors.New(strings.SplitN(msg, "\n", 2)[0])
	}
	return stdout.String(), nil
}

// extractVersion extracts the first numeric version from text ("git version 2.43.0", "Docker Compose version v2.24.0").
func extractVersion(text string) (string, bool) {
	found := versionRegex.FindString(text)
	return found, found != ""
}

// versionMeets reports whether version is greater than or equal to minimum (up to three numeric parts).
func versionMeets(version, minimum string) bool {
	a, b := versionParts(version), versionParts(minimum)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func versionParts(version string) [3]int {
	var parts [3]int
	for i, text := range strings.SplitN(version, ".", 3) {
		parts[i], _ = strconv.Atoi(text)
	}
	return parts
}

func checkDocker(ctx context.Context) Check {
	c := Check{Name: "Docker", Required: true}
	out, err := runCmd(ctx, "docker", "version", "--format", "{{.Server.Version}}")
	if err != nil {
		c.Status, c.Detail = Failure, "daemon inacessível: "+err.Error()
		c.Hint = "confira se o Docker está ligado e se o usuário está no grupo docker"
		return c
	}
	version, ok := extractVersion(out)
	if !ok {
		c.Status, c.Detail = Failure, "versão não reconhecida na saída: "+strings.TrimSpace(out)
		return c
	}
	if !versionMeets(version, minDockerVersion) {
		c.Status, c.Detail = Failure, fmt.Sprintf("versão %s; precisa de %s ou mais", version, minDockerVersion)
		c.Hint = "atualize o Docker Engine"
		return c
	}
	c.Status, c.Detail = Ok, "versão "+version+" acessível"
	return c
}

func checkCompose(ctx context.Context) Check {
	c := Check{Name: "Docker Compose", Required: true}
	out, err := runCmd(ctx, "docker", "compose", "version")
	if err != nil {
		c.Status, c.Detail = Failure, err.Error()
		c.Hint = "instale o plugin docker-compose-plugin"
		return c
	}
	version, ok := extractVersion(out)
	if !ok {
		c.Status, c.Detail = Failure, "versão não reconhecida na saída: "+strings.TrimSpace(out)
		return c
	}
	if !versionMeets(version, minComposeVersion) {
		c.Status, c.Detail = Failure, fmt.Sprintf("versão %s; precisa de %s ou mais", version, minComposeVersion)
		c.Hint = "atualize o plugin docker-compose-plugin"
		return c
	}
	c.Status, c.Detail = Ok, "versão "+version
	return c
}

func checkBuildx(ctx context.Context) Check {
	c := Check{Name: "Docker buildx", Required: true}
	out, err := runCmd(ctx, "docker", "buildx", "version")
	if err != nil {
		c.Status, c.Detail = Failure, err.Error()
		c.Hint = "instale o plugin docker-buildx"
		return c
	}
	c.Status, c.Detail = Ok, strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	return c
}

func checkGit(ctx context.Context) Check {
	c := Check{Name: "Git", Required: true}
	out, err := runCmd(ctx, "git", "--version")
	if err != nil {
		c.Status, c.Detail = Failure, err.Error()
		c.Hint = "instale o git: os repositórios dos projetos são clonados com ele"
		return c
	}
	c.Status, c.Detail = Ok, strings.TrimSpace(out)
	return c
}

func checkCores(cfg lab.Config) Check {
	total := runtime.NumCPU()
	target := lab.CountCPUs(cfg.TargetCPUs)
	generator := lab.CountCPUs(cfg.GeneratorCPUs)
	system := total - target - generator
	c := Check{
		Name: "Núcleos",
		Detail: fmt.Sprintf("%d no total: %d do ambiente testado, %d do gerador, %d para o sistema",
			total, target, generator, system),
	}
	if system < 1 {
		c.Status = Warning
		c.Hint = "não sobra núcleo para o sistema; o painel e o Docker podem interferir na medição"
		return c
	}
	c.Status = Ok
	return c
}

func checkMemory() Check {
	c := Check{Name: "Memória"}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		c.Status, c.Detail = Warning, "não foi possível ler /proc/meminfo: "+err.Error()
		return c
	}
	total, err := totalMemory(string(data))
	if err != nil {
		c.Status, c.Detail = Warning, err.Error()
		return c
	}
	c.Detail = fmt.Sprintf("%.1f GiB", float64(total)/(1<<30))
	if total < minMemory {
		c.Status = Warning
		c.Hint = "recomendado 8 GiB ou mais para o ambiente testado e o gerador rodarem juntos"
		return c
	}
	c.Status = Ok
	return c
}

// totalMemory parses MemTotal (in kB) from /proc/meminfo content and returns bytes.
func totalMemory(meminfo string) (uint64, error) {
	for _, line := range strings.Split(meminfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "MemTotal:" {
			kb, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("MemTotal ilegível: %w", err)
			}
			return kb * 1024, nil
		}
	}
	return 0, errors.New("MemTotal ausente em /proc/meminfo")
}

func checkDisk(dir string) Check {
	c := Check{Name: "Disco livre", Required: true}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		c.Status, c.Detail = Failure, fmt.Sprintf("não consultei %s: %v", dir, err)
		return c
	}
	free := uint64(st.Bavail) * uint64(st.Bsize)
	c.Detail = fmt.Sprintf("%.1f GiB livres em %s", float64(free)/(1<<30), dir)
	switch {
	case free < minDisk:
		c.Status = Failure
		c.Hint = "libere espaço: os envios, execuções e imagens ocupam o disco (veja Dados e limpeza no README)"
	case free < recommendedDisk:
		c.Status = Warning
		c.Hint = "recomendado 20 GiB ou mais para imagens e execuções acumuladas"
	default:
		c.Status = Ok
	}
	return c
}

func checkWritable(dir string) Check {
	c := Check{Name: "Escrita em dados", Required: true}
	f, err := os.CreateTemp(dir, ".diagnostico-*")
	if err != nil {
		c.Status, c.Detail = Failure, "sem escrita em "+dir+": "+err.Error()
		c.Hint = "ajuste o dono da pasta para o usuário que roda o painel"
		return c
	}
	f.Close()
	os.Remove(f.Name())
	c.Status, c.Detail = Ok, "pasta gravável"
	return c
}

// checkDataPath verifies, when the panel runs inside a container, that root is bind-mounted at the same path on the host.
func checkDataPath(ctx context.Context, root string) Check {
	c := Check{Name: "Caminho dos dados", Required: true}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		c.Status, c.Detail = Ok, "executando direto no host; raiz "+root
		return c
	}
	id, ok := containerID()
	if !ok {
		c.Status, c.Detail = Warning, "em container, mas não identifiquei o próprio container"
		c.Hint = "confirme manualmente que " + root + " é montada do host no mesmo caminho"
		return c
	}
	out, err := runCmd(ctx, "docker", "inspect", "--format", "{{json .Mounts}}", id)
	if err != nil {
		c.Status, c.Detail = Failure, "docker inspect falhou: "+err.Error()
		return c
	}
	var mounts []mountPoint
	if err := json.Unmarshal([]byte(out), &mounts); err != nil {
		c.Status, c.Detail = Failure, "lista de montagens ilegível: "+err.Error()
		return c
	}
	source, found := rootSource(mounts, root)
	switch {
	case !found:
		c.Status, c.Detail = Failure, root+" não vem de bind mount: os containers de teste não enxergam os dados"
	case source != root:
		c.Status, c.Detail = Failure, fmt.Sprintf("%s vem de %s no host; o caminho precisa ser igual dentro e fora", root, source)
	default:
		c.Status, c.Detail = Ok, root+" montada do host no mesmo caminho"
		return c
	}
	c.Hint = "monte a raiz do laboratório com o mesmo caminho dentro e fora do container (veja deploy/compose.yaml)"
	return c
}

type mountPoint struct {
	Source      string
	Destination string
}

// rootSource returns the host path for root using the most specific mount containing it.
func rootSource(mounts []mountPoint, root string) (string, bool) {
	best, found := mountPoint{}, false
	for _, m := range mounts {
		if root != m.Destination && !strings.HasPrefix(root, strings.TrimSuffix(m.Destination, "/")+"/") {
			continue
		}
		if !found || len(m.Destination) > len(best.Destination) {
			best, found = m, true
		}
	}
	if !found {
		return "", false
	}
	return best.Source + strings.TrimPrefix(root, best.Destination), true
}

// containerID looks up the current container ID in /proc and falls back to the hostname (which Docker sets to the short ID).
func containerID() (string, bool) {
	for _, file := range []string{"/proc/self/mountinfo", "/proc/self/cgroup"} {
		if data, err := os.ReadFile(file); err == nil {
			if id, ok := idInText(string(data)); ok {
				return id, true
			}
		}
	}
	if name, err := os.Hostname(); err == nil && shortIDRegex.MatchString(name) {
		return name, true
	}
	return "", false
}

func idInText(text string) (string, bool) {
	id := fullIDRegex.FindString(text)
	return id, id != ""
}

func checkImage(ctx context.Context, image string) Check {
	c := Check{Name: "Imagem do teste (" + image + ")", Required: true}
	if _, err := runCmd(ctx, "docker", "manifest", "inspect", image); err == nil {
		c.Status, c.Detail = Ok, "acessível no registry"
		return c
	}
	if _, err := runCmd(ctx, "docker", "image", "inspect", image); err == nil {
		c.Status, c.Detail = Warning, "registry inacessível; usando a imagem já baixada"
		c.Hint = "confira a rede e o proxy antes de testar em máquina nova"
		return c
	}
	c.Status, c.Detail = Failure, "não alcancei o registry nem há imagem local"
	c.Hint = "confira a rede e o proxy; depois rode docker pull " + image
	return c
}
