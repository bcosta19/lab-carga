package lab

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Variant is a named set of parts in lab-carga/montagem.json ("variantes"), such as the
// project's assumption of how homologation runs. Picking it applies its parts over the
// test's, so the test does not inherit KeepAlive, JIT or limits from another run.
type Variant struct {
	Name        string          `json:"nome"`
	Description string          `json:"descricao"`
	Setup       json.RawMessage `json:"montagem"`
	Origin      string          `json:"origem,omitempty"`
}

var validVariantName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// parseVariants reads the "variantes" of montagem.json; invalid ones become warnings.
func parseVariants(setup []byte) ([]Variant, []string) {
	var doc struct {
		Variants map[string]json.RawMessage `json:"variantes"`
	}
	if json.Unmarshal(setup, &doc) != nil || len(doc.Variants) == 0 {
		return nil, nil
	}
	var out []Variant
	var warnings []string
	allowed := map[string]bool{
		"descricao": true, "ambiente": true, "compose_entrada": true, "compose_artisan": true,
		"porta_app": true, "https": true, "banco": true, "banco_imagem": true,
		"banco_ajustes": true, "cpu_banco": true, "mem_banco": true, "sem_jit": true,
		"php": true, "base": true, "cpu_app": true, "mem_app": true, "fpm_processos": true,
		"sem_keepalive": true, "php_ini": true, "cpu_web": true, "mem_web": true,
		"redis": true, "redis_imagem": true, "cpu_redis": true, "mem_redis": true,
		"worker": true, "workers": true, "agendador": true,
	}
	for name, raw := range doc.Variants {
		var meta struct {
			Description string `json:"descricao"`
		}
		var test Params
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			warnings = append(warnings, fmt.Sprintf("variante %q inválida: informe um objeto com peças do ambiente", name))
			continue
		}
		var unknown []string
		for key := range fields {
			if !allowed[key] {
				unknown = append(unknown, key)
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			warnings = append(warnings, fmt.Sprintf("variante %q ignorada: campos fora das peças do ambiente: %s", name, strings.Join(unknown, ", ")))
			continue
		}
		switch {
		case !validVariantName.MatchString(name):
			warnings = append(warnings, fmt.Sprintf("variante %q do lab-carga/montagem.json ignorada: use letras minúsculas, números, - e _", name))
		case json.Unmarshal(raw, &meta) != nil || json.Unmarshal(raw, &test) != nil:
			warnings = append(warnings, fmt.Sprintf("variante %q do lab-carga/montagem.json inválida, ignorada", name))
		default:
			out = append(out, Variant{Name: name, Description: strings.TrimSpace(truncate(meta.Description, 400)), Setup: raw, Origin: "lab-carga/montagem.json"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	sort.Strings(warnings)
	return out, warnings
}

// FindVariant returns the variant of the upload with that name, or nil.
func (d Detection) FindVariant(name string) *Variant {
	for i := range d.Variants {
		if d.Variants[i].Name == name {
			return &d.Variants[i]
		}
	}
	return nil
}

// ApplyVariant resolves the complete environment from the project, never from a previous
// run. Load, targets and extra variables remain the caller's choices.
func ApplyVariant(u *Upload, p *Params) error {
	p.VariantNote = ""
	if p.Variant == "" {
		return nil
	}
	v := u.Detection.FindVariant(p.Variant)
	if v == nil {
		return fmt.Errorf("a variante %q não existe nesta versão do projeto", p.Variant)
	}
	resolved := DefaultParams(u).clone()
	if err := applySetup(&resolved, v.Setup); err != nil {
		return fmt.Errorf("variante %q: %w", v.Name, err)
	}
	resolved.Normalize(u.DB)
	resolved.Scenarios, resolved.Levels = slices.Clone(p.Scenarios), slices.Clone(p.Levels)
	resolved.Duration, resolved.Ramp, resolved.Profile = p.Duration, p.Ramp, p.Profile
	resolved.Situation, resolved.Weights = p.Situation, maps.Clone(p.Weights)
	resolved.Seeder, resolved.RestoreDB = p.Seeder, p.RestoreDB
	resolved.Warmup, resolved.WarmupScenario = p.Warmup, p.WarmupScenario
	resolved.Targets = p.Targets
	resolved.Targets.Groups = slices.Clone(p.Targets.Groups)
	resolved.Variables = maps.Clone(p.Variables)
	resolved.Variant, resolved.VariantNote = v.Name, v.Description
	*p = resolved
	return nil
}

// VariantParams resolves each variant of the upload over base, for the form to show.
func VariantParams(u *Upload, base Params) map[string]Params {
	out := map[string]Params{}
	for _, v := range u.Detection.Variants {
		p := base.clone()
		p.Variant = v.Name
		if ApplyVariant(u, &p) == nil {
			out[v.Name] = p
		}
	}
	return out
}

// clone copies the slices and maps too: json.Unmarshal writes into the backing array of
// an existing slice and adds to an existing map, which would change base.
func (p Params) clone() Params {
	p.Scenarios, p.Levels = slices.Clone(p.Scenarios), slices.Clone(p.Levels)
	p.Workers, p.DBSettings, p.PHPIni = slices.Clone(p.Workers), slices.Clone(p.DBSettings), slices.Clone(p.PHPIni)
	p.Targets.Groups = slices.Clone(p.Targets.Groups)
	p.Variables, p.Weights = maps.Clone(p.Variables), maps.Clone(p.Weights)
	return p
}

// homologAssumption makes a reproducible hypothesis available without changing the
// application's repository. The team can define its own variants with verified inputs.
func (d *Detection) homologAssumption() {
	if !d.Dockerfile && (d.Compose == nil || d.Compose.Error != "" || d.Compose.Entry == "") {
		return
	}
	if d.FindVariant("homolog-suposicao") != nil {
		return
	}
	setup := map[string]any{"cpu_app": "0.5", "mem_app": "500m", "sem_keepalive": false, "sem_jit": false, "fpm_processos": 0}
	port := d.DockerPort
	if c := d.Compose; c != nil && c.Error == "" && c.Entry != "" {
		setup["ambiente"], setup["compose_entrada"], setup["compose_artisan"] = EnvCompose, c.Entry, c.Artisan
		port = c.EntryPort
	} else {
		setup["ambiente"] = EnvDockerfile
	}
	if port == 0 {
		port = 80
	}
	setup["porta_app"], setup["https"] = port, port == 443 || port == 8443
	raw, _ := json.Marshal(setup)
	d.Variants = append(d.Variants, Variant{
		Name:        "homolog-suposicao",
		Description: "Hipótese não verificada: imagem/compose do projeto, aplicação com 0,5 CPU e 500M, processos PHP e KeepAlive no padrão da imagem; JIT sem desativação pelo laboratório. Não reproduz proxies externos.",
		Origin:      "hipótese do laboratório",
		Setup:       raw,
	})
}
