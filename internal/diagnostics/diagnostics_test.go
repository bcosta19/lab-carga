package diagnostics

import (
	"bytes"
	"strings"
	"testing"

	"github.com/bcosta19/lab-carga/internal/lab"
)

func TestExtractVersion(t *testing.T) {
	cases := map[string]string{
		"29.9.2\n":                                 "29.9.2",
		"git version 2.43.0":                       "2.43.0",
		"Docker Compose version v2.24.0":           "2.24.0",
		"Docker Compose version v2.24.0-desktop.1": "2.24.0",
		"Docker Compose version 5.6.1":             "5.6.1",
		"github.com/docker/buildx v0.12":           "0.12",
	}
	for input, want := range cases {
		got, ok := extractVersion(input)
		if !ok || got != want {
			t.Errorf("extractVersion(%q) = %q, %v; esperado %q", input, got, ok, want)
		}
	}
	if _, ok := extractVersion("sem números aqui"); ok {
		t.Error("texto sem versão não deveria ser reconhecido")
	}
}

func TestVersionMeets(t *testing.T) {
	cases := []struct {
		version, minimum string
		want             bool
	}{
		{"24.0.0", "24.0.0", true},
		{"29.9.2", "24.0.0", true},
		{"23.0.7", "24.0.0", false},
		{"2.24.0", "2.24.0", true},
		{"2.23.9", "2.24.0", false},
		{"5.6.1", "2.24.0", true},
		{"2.24", "2.24.0", true},
	}
	for _, c := range cases {
		if versionMeets(c.version, c.minimum) != c.want {
			t.Errorf("versionMeets(%s, %s) = %v; esperado %v", c.version, c.minimum, !c.want, c.want)
		}
	}
}

func TestTotalMemory(t *testing.T) {
	text := "MemTotal:       16318464 kB\nMemFree:         1000000 kB\n"
	total, err := totalMemory(text)
	if err != nil || total != 16318464*1024 {
		t.Fatalf("totalMemory = %d, %v", total, err)
	}
	if _, err := totalMemory("MemFree: 1 kB\n"); err == nil {
		t.Error("sem MemTotal deveria falhar")
	}
}

func TestRootSource(t *testing.T) {
	mounts := []mountPoint{
		{Source: "/srv/lab", Destination: "/srv/lab"},
		{Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"},
		{Source: "/mnt/disco", Destination: "/srv"},
	}
	cases := []struct {
		root, source string
		found        bool
	}{
		{"/srv/lab", "/srv/lab", true},
		{"/srv/lab/dados", "/srv/lab/dados", true},
		{"/srv/outro", "/mnt/disco/outro", true},
		{"/opt/lab", "", false},
		{"/srvx/lab", "", false},
	}
	for _, c := range cases {
		source, found := rootSource(mounts, c.root)
		if found != c.found || source != c.source {
			t.Errorf("rootSource(%s) = %q, %v; esperado %q, %v", c.root, source, found, c.source, c.found)
		}
	}
}

func TestIDInText(t *testing.T) {
	id := strings.Repeat("ab12", 16)
	text := "12:cpu:/system.slice/docker-" + id + ".scope\n"
	got, ok := idInText(text)
	if !ok || got != id {
		t.Errorf("idInText = %q, %v", got, ok)
	}
	if _, ok := idInText("0::/init.scope"); ok {
		t.Error("cgroup sem container não deveria ter ID")
	}
}

func TestCheckCores(t *testing.T) {
	c := lab.Config{TargetCPUs: "0-99999", GeneratorCPUs: "0"}
	if v := checkCores(c); v.Status != Warning || v.Required {
		t.Errorf("alvo maior que a máquina deveria ser só aviso, veio %s", v.Status)
	}
}

func TestWriteMarksRequiredFailure(t *testing.T) {
	r := Report{OK: false, Checks: []Check{
		{Name: "Git", Status: Ok, Detail: "git version 2.43.0"},
		{Name: "Docker", Status: Failure, Required: true, Detail: "daemon inacessível", Hint: "ligue o Docker"},
	}}
	var out bytes.Buffer
	Write(&out, r)
	text := out.String()
	for _, want := range []string{"✓ Git", "✗ Docker", "→ ligue o Docker", "falhas obrigatórias"} {
		if !strings.Contains(text, want) {
			t.Errorf("saída sem %q:\n%s", want, text)
		}
	}
}
