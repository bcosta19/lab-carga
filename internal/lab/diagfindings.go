package lab

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var (
	reLoginRequest  = regexp.MustCompile(`(?i)^POST (?:\S*/)?(?:login|entrar|signin|sign-in|autenticar)(?:/|$)`)
	reLogoutRequest = regexp.MustCompile(`(?i)^(?:POST|GET) (?:\S*/)?(?:logout|sair|signout|sign-out)(?:/|$)`)
)

// flowName drops the phase suffix the sobrecarga situation adds to the k6 scenario name.
func flowName(scenario string) string {
	for _, ph := range OverloadPhases {
		if s, ok := strings.CutSuffix(scenario, "_"+ph); ok {
			return s
		}
	}
	return scenario
}

// sessionUses lists the flows of the round when at least one of them logged in.
func sessionUses(m map[string]*SessionUse) []SessionUse {
	logins := 0
	for _, s := range m {
		logins += s.Logins
	}
	if logins == 0 {
		return nil
	}
	out := make([]SessionUse, 0, len(m))
	for _, s := range m {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scenario < out[j].Scenario })
	return out
}

// diagnosticFindings turns what the lab saw inside the environment (PHP log, database
// waits, stuck processes, logins per iteration) into findings. Each kind is reported
// once per scenario, at the lowest level where it showed up.
func diagnosticFindings(r *Report, level func(int) string) []Finding {
	var out []Finding
	add := func(lvl, title, detail, suggestion string) {
		out = append(out, Finding{lvl, title, detail, suggestion})
	}
	for _, c := range r.Scenarios {
		prefix := ""
		if len(r.Scenarios) > 1 {
			prefix = c.Name + ": "
		}
		first := func(has func(*LevelReport) bool) (*LevelReport, int) {
			var at *LevelReport
			levels := 0
			for _, n := range c.Levels {
				if has(n) {
					levels++
					if at == nil {
						at = n
					}
				}
			}
			return at, levels
		}
		since := func(n *LevelReport, levels int) string {
			if levels > 1 {
				return "a partir de " + level(n.VUs)
			}
			return "com " + level(n.VUs)
		}

		if n, levels := first(func(n *LevelReport) bool { return n.PHP != nil && len(n.PHP.Fatal) > 0 }); n != nil {
			top := n.PHP.Fatal[0]
			detail := fmt.Sprintf("%s: %s.", plural(top.N, "ocorrência", "ocorrências"), top.Name)
			if len(n.PHP.Fatal) > 1 {
				detail += fmt.Sprintf(" Outros %s no mesmo nível.", plural(len(n.PHP.Fatal)-1, "erro", "erros"))
			}
			suggestion := "Um processo PHP terminou com erro fatal durante a rodada; pode ser a aplicação ou um worker. Corrija a causa indicada e repita o teste."
			if strings.Contains(top.Name, "Allowed memory size") {
				suggestion = "O processo PHP esgotou o memory_limit. Procure recursão ou uma consulta que carrega registros demais: as pilhas das requisições lentas mostram o caminho até o ponto em que a memória acabou."
			} else if strings.Contains(top.Name, "Maximum execution time") {
				suggestion = "A requisição passou do max_execution_time. Veja nas pilhas das requisições lentas onde ela estava parada."
			}
			add(LevelCritical, fmt.Sprintf("%sErro fatal do PHP %s", prefix, since(n, levels)), detail, suggestion)
		}

		if n, levels := first(func(n *LevelReport) bool { return n.PHP != nil && len(n.PHP.Killed) > 0 }); n != nil {
			top := n.PHP.Killed[0]
			add(LevelCritical, fmt.Sprintf("%sProcessos PHP encerrados no meio da requisição %s", prefix, since(n, levels)),
				fmt.Sprintf("%s: %s.", plural(top.N, "vez", "vezes"), top.Name),
				"Um processo PHP foi encerrado durante a rodada. Confira o sinal e as pilhas; a captura isolada não determina qual resposta HTTP o cliente recebeu.")
		}

		if n, levels := first(func(n *LevelReport) bool { return n.PHP != nil && len(n.PHP.Slow) > 0 }); n != nil {
			s := n.PHP.Slow[0]
			request := s.Request
			if request == "" {
				request = "requisição sem rota identificada"
			}
			held := fmt.Sprintf("%s ficaram até %s nesse ponto (%s).",
				plural(s.Processes, "processo PHP", "processos PHP"), fmtSeconds(s.MaxSec), plural(s.Records, "registro de pilha", "registros de pilha"))
			if s.Cycle > 0 {
				where := strings.Join(s.CycleFrames, " → ")
				if where == "" {
					where = strings.Join(s.Frames[:min(len(s.Frames), 4)], " → ")
				}
				add(LevelWarning, fmt.Sprintf("%sPossível recursão em %s %s", prefix, request, since(n, levels)),
					fmt.Sprintf("A pilha capturada repete um ciclo de %d chamadas; no código do projeto: %s. %s", s.Cycle, where, held),
					"Confira se uma chamada dispara o próprio ciclo (por exemplo, um log de consulta lenta que faz outra consulta). A pilha truncada não prova que a recursão é infinita.")
			} else {
				where := strings.Join(s.AppFrames[:min(len(s.AppFrames), 3)], "; ")
				if where == "" {
					where = strings.Join(s.Frames[:min(len(s.Frames), 3)], "; ")
				}
				add(LevelWarning, fmt.Sprintf("%sRequisições paradas em %s %s", prefix, request, since(n, levels)),
					fmt.Sprintf("Passaram de %s; estavam em: %s. %s", plural(r.slowSeconds(), "segundo", "segundos"), where, held),
					"A pilha mostra onde a requisição estava quando passou do limite; o relatório técnico traz os quadros completos.")
			}
		}

		if n, levels := first(func(n *LevelReport) bool { return n.DBWaits != nil }); n != nil {
			w := n.DBWaits
			var parts []string
			if w.Lock > 0 {
				parts = append(parts, plural(w.Lock, "amostra esperando lock", "amostras esperando lock"))
			}
			if w.IdleInTx > 0 {
				parts = append(parts, plural(w.IdleInTx, "transação aberta e parada", "transações abertas e paradas"))
			}
			if w.Long > 0 {
				parts = append(parts, fmt.Sprintf("%s (até %s)", plural(w.Long, "consulta acima de 5 s", "consultas acima de 5 s"), fmtSeconds(w.MaxQuerySec)))
			}
			for _, l := range w.Log {
				parts = append(parts, fmt.Sprintf("log do banco: %q %s", l.Name, plural(l.N, "vez", "vezes")))
			}
			detail := strings.Join(parts, "; ") + "."
			if len(w.Queries) > 0 {
				detail += " Consulta mais vista: " + truncate(w.Queries[0].Name, 200)
			}
			add(LevelWarning, fmt.Sprintf("%sSessões do banco esperando %s", prefix, since(n, levels)), detail,
				"Lock e transação parada indicam disputa pela mesma linha ou transação longa (trabalho lento dentro de DB::transaction). Consulta longa: veja os planos de execução.")
		}

		if n, levels := first(func(n *LevelReport) bool { return n.Stuck != nil && n.Stuck.WithoutCPU > 0 }); n != nil {
			s := n.Stuck
			state := ""
			if len(s.States) > 0 {
				state = " Estado mais visto: " + s.States[0].Name + "."
			}
			add(LevelWarning, fmt.Sprintf("%sProcessos PHP parados sem usar CPU %s", prefix, since(n, levels)),
				fmt.Sprintf("%s de %s presos passaram de %s quase sem gastar CPU (até %s).%s",
					plural(s.WithoutCPU, "processo", "processos"), fmt.Sprint(s.Processes), plural(r.slowSeconds(), "segundo", "segundos"), fmtSeconds(s.MaxSec), state),
				"Parado sem CPU é espera por algo fora do PHP: rede (banco, API externa, SMTP) ou trava (flock, sessão em arquivo). Compare com as esperas do banco e com as pilhas das requisições lentas.")
		}

		top := c.Levels[len(c.Levels)-1]
		for _, s := range top.Sessions {
			if s.Iterations >= 3 && s.Logins*10 >= s.Iterations*9 {
				add(LevelInfo, fmt.Sprintf("%sO fluxo %s faz login a cada iteração", prefix, s.Scenario),
					fmt.Sprintf("Com %s: %s, %s e %s.", level(top.VUs), plural(s.Iterations, "iteração", "iterações"),
						plural(s.Logins, "login", "logins"), plural(s.Logouts, "logout", "logouts")),
					"Se o fluxo representa quem já está logado, entre uma vez por usuário virtual e reaproveite a sessão; senão o teste mede o bcrypt do login, não as telas.")
			}
		}
	}
	return out
}

// slowSeconds is the threshold the run used, kept on the report for its texts.
func (r *Report) slowSeconds() int {
	if r.SlowSec > 0 {
		return r.SlowSec
	}
	return Params{Targets: r.Targets}.SlowSeconds()
}

func fmtSeconds(s float64) string {
	return fmtNum(s, 1) + " s"
}
