<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref } from 'vue';
import Tooltip from './Tooltip.vue';
import Chart, { type ChartSeries } from './Chart.vue';
import Badge from './Badge.vue';
import RoundDiagnostics from './RoundDiagnostics.vue';
import { affectedRoutes, diagnosticPrompt } from '../reportDiagnostic';
import {
  formatBytes,
  formatMb,
  cpuUsagePct,
  formatDecimal,
  formatElapsed,
  levelIcon,
  formatInteger,
  rowsPerExecution,
  formatList,
  avgQueryMs,
  memUsagePct,
  formatMs,
  formatLevels,
  formatCores,
  formatNumber,
  formatPct,
  queriesPerRequest,
  formatDate,
  findResource,
  levelLabel,
  serviceLabel,
} from '../format';
import type { MetricId } from '../metrics';
import { now } from '../clock';
import type { Run, Level, ScenarioReport, EndpointReport, LevelReport, Report } from '../types';

const props = defineProps<{
  run: Run;
  report: Report;
  download?: boolean;
}>();

const scenarios = computed(() => formatList(props.report.cenarios));
const affected = computed(() => affectedRoutes(props.report));
const investigationText = computed(() => diagnosticPrompt(props.run, props.report, affected.value));

function printTechnicalReport() {
  // Closed details must be expanded before printing; restore the reader's view afterwards.
  const closed = [...document.querySelectorAll<HTMLDetailsElement>('details:not([open])')];
  closed.forEach((el) => { el.open = true; });
  window.addEventListener('afterprint', () => closed.forEach((el) => { el.open = false; }), { once: true });
  window.print();
}

function buildSeries(getter: (n: LevelReport) => number): ChartSeries[] {
  return scenarios.value.map((c) => ({
    name: c.nome,
    points: formatList(c.niveis).map((n): [number, number] => [n.vus, getter(n)]),
  }));
}

const p95Series = computed(() => buildSeries((n) => n.p95));
const throughputSeries = computed(() => buildSeries((n) => n.req_s));
const formatThroughput = (v: number) => formatNumber(v, 1);

const topLevel = (c: ScenarioReport) => formatList(c.niveis)[formatList(c.niveis).length - 1]!;
const hasQueueIssues = (c: ScenarioReport) =>
  formatList(c.niveis).some((n) => n.jobs_falhos || formatList(n.filas).length);
const formatStatusCodes = (ep: EndpointReport) =>
  formatList(ep.codigos)
    .map((c) => `${c.nome} ×${c.n}`)
    .join(', ');
// Levels are users at the same time or, in the "pessoas por minuto" profile, arrivals per minute.
const arrivals = computed(() => (props.report.perfil || props.run.parametros.perfil) === 'chegadas');
const formatUsers = (n: number) =>
  arrivals.value ? `${n} pessoas/min` : n === 1 ? '1 usuário' : `${n} usuários`;
const levelNoun = computed(() => (arrivals.value ? 'pessoas por minuto' : 'número de usuários'));
const PROFILE_NAMES: Record<string, string> = {
  escada: 'Escada: cada cenário sozinho, um nível por rodada',
  misto: 'Misto: todos os cenários ao mesmo tempo, usuários divididos pelos pesos',
  chegadas: 'Pessoas por minuto: chegadas contínuas, cada pessoa faz a jornada inteira',
  pico: 'Pico: 20% do nível, salto para o nível e volta',
  resistencia: 'Resistência: um nível por muito tempo',
};
const SITUATION_NAMES: Record<string, string> = {
  normal: 'normal',
  abertura: 'abertura (20% e salto para o nível)',
  sobrecarga: 'sobrecarga (nível, o dobro e de volta ao nível)',
  hora: 'uma hora seguida',
};
const PHASE_NAMES: Record<string, string> = { antes: 'Antes', sobrecarga: 'Com o dobro', recuperacao: 'Depois' };
const profileText = computed(() => {
  const p = props.report.perfil || props.run.parametros.perfil || 'escada';
  const s = props.report.situacao || props.run.parametros.situacao;
  return (PROFILE_NAMES[p] ?? p) + (s ? ` · situação ${SITUATION_NAMES[s] ?? s}` : '');
});
const servedPerMin = (n: LevelReport) => (n.iteracoes ?? 0) / (n.duracao_s || 1) * 60;
// Window of the steady load, when the times of the scenario were measured only on it.
// CPU columns of the routes table only appear when the application's provider reported them.
const hasRouteCpu = (c: ScenarioReport) => formatList(topLevel(c).rotas_app).some((rt) => rt.cpu_s_total !== undefined || rt.cpu_ms_med !== undefined);
const steadyOf = (c: ScenarioReport) => formatList(c.niveis).find((n) => n.regime)?.regime;
const hasGroups = (c: ScenarioReport) => formatList(c.niveis).some((n) => formatList(n.grupos).length);
const hasPhases = (c: ScenarioReport) => formatList(c.niveis).some((n) => formatList(n.fases).length);
const appResource = (n: LevelReport) => findResource(n, 'app')!;

const r = computed(() => props.run);
const p = computed(() => props.run.parametros);
const levelFileUrl = (n: LevelReport, ext: string) => `/execucoes/${r.value.id}/arquivos/${n.base}.${ext}`;

const severityWeight: Record<Level, number> = { ok: 0, info: 0, atencao: 1, critico: 2 };
const worstLevel = (c: ScenarioReport): Level =>
  formatList(c.niveis).reduce<Level>(
    (acc, n) => (severityWeight[n.status] > severityWeight[acc] ? n.status : acc),
    'ok',
  );

interface SummaryIndicator {
  id: MetricId;
  label: string;
  value: string;
  note: string;
  level: Level;
}

function buildIndicators(c: ScenarioReport): SummaryIndicator[] {
  const lvls = formatList(c.niveis);
  if (!lvls.length) return [];
  const top = topLevel(c);
  const failed = lvls.find((n) => n.status !== 'ok');
  let cap: SummaryIndicator;
  if (props.report.incompleto) {
    cap = {
      id: 'capacidade',
      label: 'Capacidade',
      value: 'Não validada',
      note: 'a coleta ficou incompleta',
      level: 'critico',
    };
  } else if (!failed) {
    cap = {
      id: 'capacidade',
      label: 'Capacidade',
      value: `Até ${formatUsers(c.capacidade)}`,
      note: 'todos os níveis testados ficaram nas metas',
      level: 'ok',
    };
  } else if (c.capacidade) {
    cap = {
      id: 'capacidade',
      label: 'Capacidade',
      value: `Até ${formatUsers(c.capacidade)}`,
      note: `saiu das metas com ${formatUsers(failed.vus)}`,
      level: 'atencao',
    };
  } else {
    cap = {
      id: 'capacidade',
      label: 'Capacidade',
      value: 'Nenhum nível atendeu',
      note: `já saiu das metas com ${formatUsers(failed.vus)}`,
      level: 'critico',
    };
  }

  const peak = lvls.reduce((a, n) => (n.req_s > a.req_s ? n : a));
  const mostErrors = lvls.reduce((a, n) => (n.erros_pct > a.erros_pct ? n : a));
  return [
    cap,
    {
      id: 'p95',
      label: `p95 com ${formatUsers(top.vus)}`,
      value: formatMs(top.p95),
      note: `meta: até ${formatMs(props.report.metas.p95_ms)}`,
      level: top.status_p95,
    },
    {
      id: 'vazao',
      label: 'Vazão máxima',
      value: `${formatDecimal(peak.req_s)} req/s`,
      note: `com ${formatUsers(peak.vus)}`,
      level: 'info',
    },
    {
      id: 'erros',
      label: 'Maior taxa de erros',
      value: formatPct(mostErrors.erros_pct),
      note: mostErrors.erros_pct
        ? `com ${formatUsers(mostErrors.vus)} · meta: até ${formatPct(props.report.metas.erros_pct)}`
        : 'nenhum erro em nenhum nível',
      level: mostErrors.status_erros,
    },
  ];
}

const activeTab = ref(0);
const hasTabs = computed(() => !props.download && scenarios.value.length > 1);
const visibleScenarios = computed(() =>
  hasTabs.value
    ? [scenarios.value[Math.min(activeTab.value, scenarios.value.length - 1)]!]
    : scenarios.value,
);

const endpointLevels = (c: ScenarioReport) => {
  const top = topLevel(c);
  return [top, ...formatList(c.niveis).filter((n) => n.vus !== top.vus)];
};

type EndpointCol = 'nome' | 'req' | 'p50' | 'p95' | 'p99' | 'max' | 'erros_pct' | 'status';
const endpointCols: { col: EndpointCol; title: string; metric?: MetricId; numeric?: boolean }[] = [
  { col: 'nome', title: 'Endpoint' },
  { col: 'req', title: 'Requisições', metric: 'requisicoes', numeric: true },
  { col: 'p50', title: 'p50', metric: 'p50', numeric: true },
  { col: 'p95', title: 'p95', metric: 'p95', numeric: true },
  { col: 'p99', title: 'p99', metric: 'p99', numeric: true },
  { col: 'max', title: 'Máximo', metric: 'maximo', numeric: true },
  { col: 'erros_pct', title: 'Erros', metric: 'erros', numeric: true },
  { col: 'status', title: 'Resultado' },
];

const sortState = reactive<{ col: EndpointCol; asc: boolean }>({ col: 'p95', asc: false });
const epFilters = reactive<Record<string, string>>({});
const tableKey = (c: ScenarioReport, n: LevelReport) => `${c.nome}|${n.vus}`;

function sortBy(col: EndpointCol, ev: Event) {
  if (ev.target instanceof Element && ev.target.closest('.tooltip')) return;
  if (ev instanceof KeyboardEvent) {
    if (ev.target !== ev.currentTarget || (ev.key !== 'Enter' && ev.key !== ' ')) return;
    ev.preventDefault();
  }
  if (sortState.col === col) sortState.asc = !sortState.asc;
  else {
    sortState.col = col;
    sortState.asc = col === 'nome';
  }
}

function sortClass(col: EndpointCol) {
  if (sortState.col !== col) return ['sortable', ''];
  return ['sortable', sortState.asc ? 'asc' : 'desc'];
}

function ariaSort(col: EndpointCol) {
  if (sortState.col !== col) return 'none';
  return sortState.asc ? 'ascending' : 'descending';
}

function endpointVal(ep: EndpointReport, col: EndpointCol): number | string {
  if (col === 'nome') return ep.nome;
  if (col === 'status') return severityWeight[ep.status];
  return ep[col];
}

const sortedEndpointTables = computed(() => {
  const map = new Map<string, EndpointReport[]>();
  const dir = sortState.asc ? 1 : -1;
  for (const c of scenarios.value) {
    for (const n of formatList(c.niveis)) {
      const k = tableKey(c, n);
      const filterText = (epFilters[k] ?? '').trim().toLowerCase();
      const eps = formatList(n.endpoints).filter(
        (ep) => !filterText || ep.nome.toLowerCase().includes(filterText),
      );
      eps.sort((a, b) => {
        const va = endpointVal(a, sortState.col);
        const vb = endpointVal(b, sortState.col);
        return dir * (typeof va === 'string' ? va.localeCompare(String(vb)) : va - (vb as number));
      });
      map.set(k, eps);
    }
  }
  return map;
});

const getEndpoints = (c: ScenarioReport, n: LevelReport) =>
  sortedEndpointTables.value.get(tableKey(c, n)) ?? [];
const onFilterEndpoints = (k: string, ev: Event) =>
  (epFilters[k] = (ev.target as HTMLInputElement).value);

const copyFeedback = ref<{ key: string; ok: boolean } | null>(null);
let copyResetTimer = 0;

function legacyCopy(text: string): boolean {
  const area = document.createElement('textarea');
  area.value = text;
  area.setAttribute('readonly', '');
  area.style.position = 'fixed';
  area.style.opacity = '0';
  document.body.appendChild(area);
  area.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  area.remove();
  return ok;
}

async function copyQuery(text: string, k: string) {
  let ok = false;
  if (navigator.clipboard && window.isSecureContext) {
    ok = await navigator.clipboard.writeText(text).then(
      () => true,
      () => false,
    );
  }
  if (!ok) ok = legacyCopy(text);
  copyFeedback.value = { key: k, ok };
  clearTimeout(copyResetTimer);
  copyResetTimer = window.setTimeout(() => (copyFeedback.value = null), 1600);
}

function copyButtonLabel(k: string) {
  if (copyFeedback.value?.key !== k) return 'Copiar';
  return copyFeedback.value.ok ? 'Copiado' : 'Não copiou';
}

const queryKey = (c: ScenarioReport, i: number) => `${c.nome}|${i}`;
const rowsColumnLabel = computed(() =>
  props.report.banco === 'mysql' ? 'Linhas lidas' : 'Linhas devolvidas',
);

onBeforeUnmount(() => clearTimeout(copyResetTimer));
</script>

<template>
  <div class="card verdict" :class="report.veredito.nivel">
    <div class="verdict-icon" aria-hidden="true">{{ levelIcon(report.veredito.nivel) }}</div>
    <div>
      <div class="small muted">Resultado · {{ levelLabel(report.veredito.nivel) }}
        <Tooltip metric="veredito" /></div>
      <h2>{{ report.veredito.titulo }}</h2>
      <p>{{ report.veredito.resumo }}</p>
      <div class="verdict-targets">
        <span>Meta de tempo: p95 até {{ formatMs(report.metas.p95_ms) }}<template
          v-if="formatList(report.metas.grupos).length"> nos demais acessos</template></span>
        <span v-for="g in formatList(report.metas.grupos)" :key="g.prefixo">{{ g.nome }}: p95 até {{ formatMs(g.p95_ms) }}</span>
        <span v-if="report.metas.max_ms">Nenhum acesso acima de {{ formatMs(report.metas.max_ms) }}</span>
        <span v-if="arrivals">Ninguém sem atendimento</span>
        <span>Erros até {{ formatPct(report.metas.erros_pct) }}</span>
        <span>Verificações ok a partir de {{ formatPct(report.metas.checks_pct) }}</span>
        <span v-if="report.metas.pico_producao">Pico real em produção: {{ report.metas.pico_producao }}</span>
      </div>
    </div>
  </div>

  <template v-for="c in scenarios" :key="'i' + c.nome">
    <div v-if="scenarios.length > 1" class="small muted mt-[18px] -mb-2">Cenário <code>{{ c.nome }}</code></div>
    <div class="indicators">
      <div v-for="ind in buildIndicators(c)" :key="ind.id" class="indicator" :class="ind.level">
        <div class="label">{{ ind.label }} <Tooltip :metric="ind.id" /></div>
        <div class="val">{{ ind.value }}</div>
        <div class="note">{{ ind.note }}</div>
      </div>
    </div>
  </template>

  <p class="small muted">
    <b>p95</b>: 95% das requisições terminaram até esse tempo. Os números servem para comparar versões e achar
    gargalos, não para prever a produção.
  </p>
  <slot name="after-summary" />
  <section class="card report-actions">
    <h2>Relatório técnico</h2>
    <p>Para o PDF, escolha <b>Salvar como PDF</b> na janela de impressão.</p>
    <div class="flex flex-wrap gap-2">
      <button class="btn" type="button" @click="printTechnicalReport">Emitir PDF técnico</button>
      <button class="btn secondary" type="button" @click="copyQuery(investigationText, 'investigation')">
        {{ copyFeedback?.key === 'investigation' ? copyButtonLabel('investigation') : 'Copiar diagnóstico para o agente' }}
      </button>
    </div>
    <details>
      <summary>Texto pronto para copiar e colar</summary>
      <p class="small muted">Não inclui variáveis de ambiente, tokens nem valores literais das consultas (só padrões
        normalizados). Os planos de execução podem conter valores da massa do laboratório. Revise antes de compartilhar.</p>
      <textarea :value="investigationText" readonly rows="12" aria-label="Diagnóstico para copiar e colar"></textarea>
    </details>
  </section>

  <template v-if="formatList(report.achados).length">
    <h2>O que observar</h2>
    <div class="card">
      <div v-for="(finding, i) in formatList(report.achados)" :key="i" class="finding">
        <Badge :level="finding.nivel" icon-only />
        <div class="title">{{ finding.titulo }}</div>
        <div class="body">
          <div>{{ finding.detalhe }}</div>
          <div v-if="finding.sugestao" class="suggestion"><b>O que fazer:</b> {{ finding.sugestao }}</div>
        </div>
      </div>
    </div>
  </template>
  <section>
    <h2>Rotas afetadas e evidências</h2>
    <p class="small muted">Uma rodada por rota e cenário, priorizando erros e p95 acima da meta.
      A referência é o menor nível coletado, não um teste sem carga.</p>
    <p v-if="!affected.length">Nenhuma rota excedeu as metas nem dobrou o p95 do menor nível.</p>
    <div v-else class="table-wrap">
      <table>
        <thead><tr>
          <th>Rota / cenário</th><th>Carga</th><th>p95 referência → medido</th><th>Meta p95</th>
          <th>p99 / máximo</th><th>Erros</th><th>Evidências</th>
        </tr></thead>
        <tbody>
          <tr v-for="row in affected" :key="`${row.scenario}|${row.endpoint.nome}`">
            <td><code>{{ row.endpoint.nome }}</code><br><small>{{ row.scenario }}</small></td>
            <td>{{ formatUsers(row.round.vus) }}</td>
            <td>{{ formatMs(row.baselineP95) }} → {{ formatMs(row.endpoint.p95) }}</td>
            <td>{{ formatMs(row.targetP95) }}</td>
            <td>{{ formatMs(row.endpoint.p99) }} / {{ formatMs(row.endpoint.max) }}</td>
            <td>{{ row.endpoint.erros }}/{{ row.endpoint.req }} ({{ formatPct(row.endpoint.erros_pct) }})</td>
            <td>{{ row.reasons.join('; ') }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>

  <p class="small muted">Perfil de carga: {{ profileText }} <Tooltip metric="perfil" /></p>

  <h2>Desempenho conforme {{ arrivals ? 'as pessoas por minuto aumentam' : 'os usuários aumentam' }}</h2>
  <div class="grid-2">
    <div class="card">
      <Chart
        :title="`Tempo de resposta (p95) por ${levelNoun}`"
        unit=""
        :series="p95Series"
        :target="report.metas.p95_ms"
        :format="formatMs"
      />
      <p class="small muted">A linha tracejada é a meta. Pontos acima dela estão lentos demais.</p>
    </div>
    <div class="card">
      <Chart
        :title="`Vazão (requisições por segundo) por ${levelNoun}`"
        unit="req/s"
        :series="throughputSeries"
        :target="0"
        :format="formatThroughput"
      />
      <p class="small muted">Quando a vazão para de subir e o p95 continua subindo, o ambiente chegou ao limite.</p>
    </div>
  </div>

  <template v-if="hasTabs">
    <h2>Detalhes por cenário</h2>
    <div class="tabs" role="tablist">
      <button
        v-for="(c, i) in scenarios"
        :key="c.nome"
        type="button"
        role="tab"
        :aria-selected="i === activeTab"
        :class="{ active: i === activeTab }"
        @click="activeTab = i"
      >
        <Badge :level="worstLevel(c)" icon-only />{{ c.nome }}
      </button>
    </div>
  </template>

  <template v-for="c in visibleScenarios" :key="c.nome">
    <h2 v-if="!hasTabs">Cenário <code>{{ c.nome }}</code></h2>
    <h3>Resultado de cada nível</h3>
    <div class="table-wrap">
      <table>
        <tr>
          <th v-if="arrivals" class="num">Pessoas/min <Tooltip metric="pessoas_min" /></th>
          <th v-else class="num">Usuários <Tooltip metric="usuarios" /></th>
          <th>Resultado</th>
          <th v-if="arrivals" class="num" title="Jornadas concluídas por minuto">Atendidas/min</th>
          <th v-if="arrivals" class="num">Sem atendimento <Tooltip metric="sem_atendimento" /></th>
          <th class="num">Req/s <Tooltip metric="vazao" /></th>
          <th class="num">p50 <Tooltip metric="p50" /></th>
          <th class="num">p95 <Tooltip metric="p95" /></th>
          <th class="num">p99 <Tooltip metric="p99" /></th>
          <th class="num">Erros <Tooltip metric="erros" /></th>
          <th class="num">Verificações <Tooltip metric="verificacoes" /></th>
          <th class="num">CPU do PHP <Tooltip metric="cpu" /></th>
          <th class="num">Memória do PHP <Tooltip metric="memoria" /></th>
        </tr>
        <tr v-for="n in formatList(c.niveis)" :key="n.vus">
          <td class="num"><b>{{ n.vus }}</b></td>
          <td><Badge :level="n.status" /></td>
          <td v-if="arrivals" class="num">{{ formatDecimal(servedPerMin(n)) }}</td>
          <td v-if="arrivals" class="num">{{ formatInteger(n.sem_atendimento ?? 0) }}
            <Badge :level="n.sem_atendimento ? 'critico' : 'ok'" icon-only /></td>
          <td class="num">{{ formatDecimal(n.req_s) }}</td>
          <td class="num">{{ formatMs(n.p50) }}</td>
          <td class="num">
            {{ formatMs(n.p95) }} <Badge :level="n.status_p95" icon-only /><template v-if="n.p95_conexao > 50"
              ><br /><span
                class="small muted"
                title="Tempo até conseguir a conexão (TCP/TLS e fila do servidor para aceitar), já somado ao p95"
                >conexão {{ formatMs(n.p95_conexao) }}</span
              >
              <Tooltip metric="conexao" /></template
            ><template v-if="n.p95_demais !== undefined && formatList(n.grupos).length"
              ><br /><span class="small muted">demais acessos {{ formatMs(n.p95_demais) }}</span></template
            >
          </td>
          <td class="num">{{ formatMs(n.p99) }}<template v-if="n.status_max">
            <br /><span class="small muted">máx. {{ formatMs(n.max) }}</span> <Badge :level="n.status_max" icon-only /></template></td>
          <td class="num">{{ formatPct(n.erros_pct) }} <Badge :level="n.status_erros" icon-only /></td>
          <td class="num">
            <template v-if="n.tem_checks">{{ formatPct(n.checks_pct) }} <Badge :level="n.status_checks" icon-only /></template
            ><span v-else class="muted">–</span>
          </td>
          <template v-if="findResource(n, 'app')">
            <td class="num">
              {{ formatInteger(cpuUsagePct(appResource(n))) }}%<span class="mini-bar" :class="{ high: cpuUsagePct(appResource(n)) >= 85 }"
                ><b :style="`width:${formatInteger(cpuUsagePct(appResource(n)))}%`"></b
              ></span>
            </td>
            <td class="num">
              {{ formatBytes(appResource(n).mem_max) }}<span class="mini-bar" :class="{ high: memUsagePct(appResource(n)) >= 90 }"
                ><b :style="`width:${formatInteger(memUsagePct(appResource(n)))}%`"></b
              ></span>
            </td>
          </template>
          <template v-else>
            <td class="num muted">–</td>
            <td class="num muted">–</td>
          </template>
        </tr>
      </table>
    </div>
    <p v-if="steadyOf(c)" class="small muted">
      Tempos (p50, p95, p99, máximo) e req/s são medidos <b>em regime</b>: contam só as requisições que começaram depois da
      entrada gradual ({{ steadyOf(c)!.rampa_s }} s) e antes do fim da carga constante ({{ steadyOf(c)!.duracao_s }} s). A
      rampa, em que todos os usuários entram de uma vez, e o encerramento, em que as últimas requisições terminam com o
      sistema ocioso, ficam de fora. Erros, códigos HTTP, verificações e iterações cobrem a execução inteira.
    </p>
    <p class="small muted">
      CPU (média) e memória (pico) do container PHP. A barra fica vermelha a partir de 85% do limite de CPU ou
      90% do de memória.
    </p>

    <h3>Diagnóstico automático de cada rodada</h3>
    <RoundDiagnostics
      v-for="n in formatList(c.niveis)"
      :key="n.base || n.vus"
      :round="n"
      :label="formatUsers(n.vus)"
      :slow-seconds="report.limite_lenta_s"
      :run-id="download ? undefined : r.id"
    />

    <template v-if="hasGroups(c)">
      <h3>Metas por tipo de acesso</h3>
      <div class="table-wrap">
        <table>
          <tr>
            <th class="num">{{ arrivals ? 'Pessoas/min' : 'Usuários' }}</th>
            <th>Grupo</th>
            <th>Requisições que começam com</th>
            <th class="num">Requisições</th>
            <th class="num">p95</th>
            <th class="num">Meta</th>
          </tr>
          <template v-for="n in formatList(c.niveis)" :key="n.vus">
            <tr v-for="g in formatList(n.grupos)" :key="`${n.vus}-${g.prefixo}`">
              <td class="num"><b>{{ n.vus }}</b></td>
              <td>{{ g.nome }}</td>
              <td><code>{{ g.prefixo }}</code></td>
              <td class="num">{{ formatInteger(g.requisicoes) }}<template v-if="g.amostras"
                ><br /><span class="small muted">p95 de {{ formatInteger(g.amostras) }}</span></template></td>
              <td class="num">
                <template v-if="g.requisicoes">{{ formatMs(g.p95) }} <Badge :level="g.status" icon-only /></template>
                <span v-else class="muted">nenhuma requisição</span>
              </td>
              <td class="num">{{ formatMs(g.meta_ms) }}</td>
            </tr>
          </template>
        </table>
      </div>
      <p class="small muted">O p95 de cada grupo junta todas as requisições dele{{ steadyOf(c) ? ' em regime' : '' }}; a meta geral vale para as demais.</p>
    </template>

    <template v-if="hasPhases(c)">
      <h3>Sobrecarga: antes, com o dobro e depois</h3>
      <div class="table-wrap">
        <table>
          <tr>
            <th class="num">{{ arrivals ? 'Pessoas/min' : 'Usuários' }}</th>
            <th>Fase</th>
            <th class="num">Requisições</th>
            <th class="num">p95</th>
            <th class="num">Erros</th>
            <th class="num">Sem atendimento</th>
            <th>Voltou ao normal?</th>
          </tr>
          <template v-for="n in formatList(c.niveis)" :key="n.vus">
            <tr v-for="(ph, i) in formatList(n.fases)" :key="`${n.vus}-${ph.fase}`">
              <td class="num"><b>{{ n.vus }}</b><template v-if="ph.fase === 'sobrecarga'"> × 2</template></td>
              <td>{{ PHASE_NAMES[ph.fase] ?? ph.fase }}</td>
              <td class="num">{{ formatInteger(ph.requisicoes) }}</td>
              <td class="num">{{ formatMs(ph.p95) }}</td>
              <td class="num">{{ formatPct(ph.erros_pct) }}</td>
              <td class="num">{{ formatInteger(ph.sem_atendimento) }}</td>
              <td>
                <template v-if="i === formatList(n.fases).length - 1 && n.recuperou !== undefined">
                  <Badge :level="n.recuperou ? 'ok' : 'critico'" /> {{ n.recuperou ? 'sim' : 'não' }}</template>
              </td>
            </tr>
          </template>
        </table>
      </div>
      <p class="small muted">O nível passa se a fase antes ficou nas metas e, depois do dobro, o p95 voltou a no máximo
        1,5× o de antes (ou ficou dentro da meta), sem mais erros e sem pessoas sem atendimento.
        <Tooltip metric="situacao" /></p>
    </template>

    <template v-if="formatList(c.niveis).length">
      <h3>Telas e endpoints</h3>
      <p class="small muted">
        Um quadro por nível. Clique no título de uma coluna para ordenar.
      </p>
      <details v-for="n in endpointLevels(c)" :key="n.vus" :open="n.vus === topLevel(c).vus">
        <summary>Endpoints com {{ formatUsers(n.vus) }}</summary>
        <div v-if="formatList(n.endpoints).length > 8" class="ep-filter">
          <input
            type="search"
            placeholder="Filtrar endpoints…"
            aria-label="Filtrar endpoints"
            :value="epFilters[tableKey(c, n)] ?? ''"
            @input="onFilterEndpoints(tableKey(c, n), $event)"
          />
          <span v-if="epFilters[tableKey(c, n)]" class="small muted"
            >{{ getEndpoints(c, n).length }} de {{ formatList(n.endpoints).length }}</span
          >
        </div>
        <div class="table-wrap">
          <table>
            <tr>
              <th
                v-for="k in endpointCols"
                :key="k.col"
                :class="[{ num: k.numeric }, ...sortClass(k.col)]"
                :aria-sort="ariaSort(k.col)"
                tabindex="0"
                @click="sortBy(k.col, $event)"
                @keydown="sortBy(k.col, $event)"
              >
                {{ k.title }} <Tooltip v-if="k.metric" :metric="k.metric" />
              </th>
            </tr>
            <tr v-for="ep in getEndpoints(c, n)" :key="ep.nome">
              <td><code>{{ ep.nome }}</code></td>
              <td class="num">{{ ep.req }}<template v-if="ep.amostras"
                ><br /><span class="small muted" title="Os tempos desta linha usam só as requisições em regime"
                  >{{ ep.amostras }} em regime</span></template></td>
              <td class="num">{{ formatMs(ep.p50) }}</td>
              <td class="num"><b>{{ formatMs(ep.p95) }}</b></td>
              <td class="num">{{ formatMs(ep.p99) }}</td>
              <td class="num">{{ formatMs(ep.max) }}</td>
              <td class="num">
                <template v-if="ep.erros"
                  >{{ formatPct(ep.erros_pct) }}<br /><span class="small muted">{{ formatStatusCodes(ep) }}</span></template
                ><template v-else>0</template>
              </td>
              <td><Badge :level="ep.status" /></td>
            </tr>
            <tr v-if="!getEndpoints(c, n).length">
              <td :colspan="endpointCols.length" class="muted">Nenhum endpoint com “{{ epFilters[tableKey(c, n)] }}”.</td>
            </tr>
          </table>
        </div>
      </details>

      <details v-if="formatList(topLevel(c).queries).length">
        <summary>Consultas ao banco que mais tomaram tempo com {{ formatUsers(topLevel(c).vus) }}</summary>
        <p class="small muted">
          {{ topLevel(c).queries_total }} consultas no total, {{ formatDecimal(queriesPerRequest(topLevel(c))) }} por requisição
          <Tooltip metric="consultas_por_req" />
        </p>
        <div class="table-wrap">
          <table>
            <tr>
              <th class="num">Tempo total</th>
              <th class="num">Execuções</th>
              <th class="num">Média</th>
              <th class="num">{{ rowsColumnLabel }}/exec. <Tooltip metric="linhas_lidas" /></th>
              <th>Consulta <Tooltip metric="consultas" /></th>
              <th v-if="!download"></th>
            </tr>
            <tr v-for="(q, i) in formatList(topLevel(c).queries)" :key="i">
              <td class="num">{{ formatDecimal(q.total_s) }} s</td>
              <td class="num">{{ q.execucoes }}</td>
              <td class="num">{{ formatMs(avgQueryMs(q)) }}</td>
              <td class="num">{{ rowsPerExecution(q) }}</td>
              <td><code>{{ q.consulta }}</code></td>
              <td v-if="!download">
                <button type="button" class="btn ghost small" @click="copyQuery(q.consulta, queryKey(c, i))">
                  {{ copyButtonLabel(queryKey(c, i)) }}
                </button>
              </td>
            </tr>
          </table>
        </div>
      </details>

      <details v-if="formatList(topLevel(c).planos).length">
        <summary>Planos de execução (EXPLAIN ANALYZE) com {{ formatUsers(topLevel(c).vus) }}
          <Tooltip metric="planos" /></summary>
        <p class="small muted">Rodados após a rodada, com o banco ocioso, numa transação somente leitura. Plano rápido
          aqui com requisições lentas sob carga indica fila ou saturação, não a consulta em si.</p>
        <div v-for="(pl, i) in formatList(topLevel(c).planos)" :key="i">
          <p class="small"><code>{{ pl.consulta }}</code></p>
          <p v-if="pl.erro" class="small muted">Não foi possível obter o plano: {{ pl.erro }}</p>
          <pre v-if="pl.plano">{{ pl.plano }}</pre>
        </div>
      </details>

      <details v-if="formatList(topLevel(c).rotas_app).length">
        <summary>Consultas e memória por rota (medidas pela aplicação) com {{ formatUsers(topLevel(c).vus) }}
          <Tooltip metric="rotas_app" /></summary>
        <div class="table-wrap">
          <table>
            <tr>
              <th>Rota</th>
              <th class="num">Requisições</th>
              <th class="num">Consultas/req (média)</th>
              <th class="num">Consultas/req (máx.)</th>
              <th class="num">Tempo no banco/req</th>
              <th class="num">Memória média</th>
              <th class="num">Memória máx.</th>
              <template v-if="hasRouteCpu(c)">
                <th class="num">CPU/req ms</th>
                <th class="num">CPU total s</th>
                <th class="num">Tempo no PHP/req ms</th>
              </template>
            </tr>
            <tr v-for="rt in formatList(topLevel(c).rotas_app)" :key="rt.rota">
              <td><code>{{ rt.rota }}</code></td>
              <td class="num">{{ rt.req }}</td>
              <td class="num">{{ formatDecimal(rt.consultas_med) }}</td>
              <td class="num">{{ rt.consultas_max }}</td>
              <td class="num">{{ formatMs(rt.consultas_ms_med) }}</td>
              <td class="num">{{ formatMb(rt.memoria_med) }}</td>
              <td class="num">{{ formatMb(rt.memoria_max) }}</td>
              <template v-if="hasRouteCpu(c)">
                <td class="num">{{ rt.cpu_ms_med !== undefined ? formatDecimal(rt.cpu_ms_med) : '–' }}</td>
                <td class="num">{{ rt.cpu_s_total !== undefined ? formatDecimal(rt.cpu_s_total) : '–' }}</td>
                <td class="num">{{ rt.duracao_ms_med !== undefined ? formatDecimal(rt.duracao_ms_med) : '–' }}</td>
              </template>
            </tr>
          </table>
        </div>
        <p v-if="hasRouteCpu(c)" class="small muted">
          Com CPU, as rotas vêm ordenadas pelo total de CPU, as que mais gastam primeiro. Sob saturação o tempo medido
          pelo k6 é quase todo espera em fila, então a CPU mostra qual rota realmente consome processamento. “Tempo no
          PHP” alto com CPU baixa é espera (banco, trava, E/S ou limite de CPU do container); CPU alta é o código da
          própria rota.
        </p>
        <p v-else class="small muted">
          Esta aplicação tem uma versão anterior do <code>LabCargaServiceProvider</code>, que não registra CPU nem tempo
          dentro do PHP por rota. Substitua-o pelo arquivo que vem no diagnóstico copiado para ver essas colunas.
        </p>
      </details>
      <p v-else class="small muted">Consultas e memória por rota não foram medidas: a aplicação não tem o
        <code>LabCargaServiceProvider</code> ou o container não permitiu a coleta (veja o log da execução). O arquivo e as
        instruções estão no diagnóstico copiado e no prompt de preparação.</p>

      <details v-if="topLevel(c).tem_filas" :open="hasQueueIssues(c)">
        <summary>Filas de jobs ao fim de cada nível</summary>
        <div class="table-wrap">
          <table>
            <tr>
              <th class="num">Usuários</th>
              <th>Jobs pendentes por fila <Tooltip metric="jobs_pendentes" /></th>
              <th class="num">Jobs com falha <Tooltip metric="jobs_falhos" /></th>
            </tr>
            <tr v-for="n in formatList(c.niveis)" :key="n.vus">
              <td class="num"><b>{{ n.vus }}</b></td>
              <td>
                <template v-if="formatList(n.filas).length"
                  ><template v-for="(f, i) in formatList(n.filas)" :key="f.nome"
                    ><template v-if="i">, </template><code>{{ f.nome }}</code>: {{ f.n }}</template
                  ></template
                ><span v-else class="muted">nenhum</span>
              </td>
              <td class="num">{{ n.jobs_falhos }}</td>
            </tr>
          </table>
        </div>
      </details>
    </template>

    <details>
      <summary>CPU e memória de cada serviço</summary>
      <p class="small muted">CPU em núcleos: 1 é um núcleo inteiro ocupado. Memória é o pico no nível.</p>
      <div class="table-wrap">
        <table>
          <tr>
            <th class="num">Usuários</th>
            <th>Serviço</th>
            <th class="num">CPU média <Tooltip metric="cpu" /></th>
            <th class="num">CPU máxima</th>
            <th class="num">Limite</th>
            <th class="num">Memória (pico) <Tooltip metric="memoria" /></th>
            <th class="num">Limite</th>
            <th>PHP-FPM <Tooltip metric="processos_php" /></th>
          </tr>
          <template v-for="n in formatList(c.niveis)" :key="n.vus">
            <tr v-for="(rc, i) in formatList(n.recursos)" :key="rc.servico">
              <td class="num"><b v-if="i === 0">{{ n.vus }}</b></td>
              <td>{{ serviceLabel(rc.servico) }}</td>
              <td class="num">{{ formatCores(rc.cpu_med) }} núcleo(s)</td>
              <td class="num">{{ formatCores(rc.cpu_max) }}</td>
              <td class="num">{{ formatCores(rc.limite_cpu) }}</td>
              <td class="num">{{ formatBytes(rc.mem_max) }}</td>
              <td class="num">{{ formatBytes(rc.limite_mem) }}</td>
              <td class="small">
                <template v-if="rc.servico === 'app' && n.fpm"
                  >{{ n.fpm.ativos_max }} de {{ n.fpm.processos }} processos ocupados<template v-if="n.fpm.fila_max"
                    >, fila {{ n.fpm.fila_max }}</template
                  ><template v-if="n.fpm.memoria_req_max"
                    >; maior requisição {{ formatMb(n.fpm.memoria_req_max) }}</template
                  ><template v-if="n.fpm.memoria_soma_max"
                    >; soma dos processos {{ formatMb(n.fpm.memoria_soma_max) }}</template
                  ><Tooltip v-if="n.fpm.memoria_req_max || n.fpm.memoria_soma_max" metric="memoria_php" /></template
                >
              </td>
            </tr>
          </template>
        </table>
      </div>
    </details>

    <p v-if="!download" class="small no-print">
      Relatórios do k6 com gráficos ao longo do tempo:
      <template v-for="n in formatList(c.niveis)" :key="n.vus">
        <template v-if="n.tem_html">
          <a :href="levelFileUrl(n, 'html')" target="_blank">{{ formatUsers(n.vus) }}</a>{{ ' · ' }}
        </template>
      </template>
      dados brutos:
      <template v-for="n in formatList(c.niveis)" :key="n.vus">
        <a :href="levelFileUrl(n, 'json.gz')">{{ n.vus }}</a>{{ ' ' }}
      </template>
    </p>
  </template>

  <section class="card">
    <h2>Identificação</h2>
    <dl class="meta">
      <dt>Projeto / execução</dt><dd>{{ run.projeto }} / {{ run.id }}</dd>
      <dt>Branch / commit</dt><dd>{{ run.branch || 'não registrada' }} / <code>{{ run.commit || 'não registrado' }}</code></dd>
      <dt>Perfil e situação</dt><dd>{{ profileText }}</dd>
      <dt>Gerado em</dt><dd>{{ formatDate(report.gerado_em) }}</dd>
    </dl>
  </section>
  <h2>Parâmetros e ambiente</h2>
  <div class="grid-2">
    <div class="card">
      <dl class="meta-list">
        <dt>Projeto</dt>
        <dd>{{ r.projeto }}</dd>
        <dt>Enviado por</dt>
        <dd>{{ r.solicitante }}</dd>
        <dt>Data</dt>
        <dd>
          {{ formatDate(r.criada_em) }}<template v-if="r.iniciada_em">
            · duração {{ formatElapsed(r.iniciada_em, r.terminada_em, now) }}</template
          >
        </dd>
        <dt>Perfil</dt>
        <dd>{{ profileText }}</dd>
        <dt>{{ arrivals ? 'Pessoas por minuto' : 'Usuários' }}</dt>
        <dd>
          {{ formatLevels(p.niveis) }}, {{ p.duracao }} cada nível<template v-if="p.rampa_s"
            >, entrando ao longo de {{ p.rampa_s }} s <Tooltip metric="rampa" /></template
          ><template v-else>, todos ao mesmo tempo</template>
        </dd>
        <dt>Banco de dados</dt>
        <dd>
          {{ p.nome_banco }}<template v-if="formatList(p.banco_ajustes).length">
            (<code>{{ formatList(p.banco_ajustes).join(' ') }}</code>)</template
          >, seeder <code v-if="p.seeder">{{ p.seeder }}</code
          ><template v-else>nenhum</template
          ><template v-if="p.restaurar_banco">, restaurado antes de cada nível</template
          ><template v-if="p.banco === 'pgsql' && p.sem_jit">, JIT do PostgreSQL solicitado desligado</template>
        </dd>
      </dl>
    </div>
    <div class="card">
      <dl class="meta-list">
        <template v-if="r.ambiente">
          <dt>Ambiente</dt>
          <dd>
            {{ r.ambiente.imagem }}<template v-if="r.ambiente.php"> · PHP {{ r.ambiente.php }}</template
            ><template v-if="r.ambiente.opcache"> · OPcache {{ r.ambiente.opcache }}</template>
          </dd>
        </template>
        <dt>Limites</dt>
        <dd>
          PHP: {{ p.cpu_app }} CPU / {{ p.mem_app }}<template v-if="r.ambiente?.fpm">
            ({{ r.ambiente.fpm }} processos PHP-FPM)</template
          >
          · banco: {{ p.cpu_banco }} CPU / {{ p.mem_banco }}<template v-if="p.redis">
            · {{ p.nome_redis }}: {{ p.cpu_redis }} CPU / {{ p.mem_redis }}</template
          >
        </dd>
        <template v-if="formatList(p.php_ini).length">
          <dt>php.ini</dt>
          <dd><code>{{ formatList(p.php_ini).join(' ') }}</code></dd>
        </template>
        <template v-if="r.commit">
          <dt>Commit</dt>
          <dd><code>{{ r.commit.slice(0, 10) }}</code></dd>
        </template>
        <template v-if="r.ambiente">
          <dt>Máquina</dt>
          <dd>{{ r.ambiente.host }} · {{ r.ambiente.cpus_host }} CPUs · {{ r.ambiente.memoria_host }}</dd>
          <dt>Núcleos</dt>
          <dd>ambiente {{ r.ambiente.cpus_alvo }} · gerador de carga {{ r.ambiente.cpus_gerador }}
            <Tooltip metric="gerador" /></dd>
        </template>
      </dl>
    </div>
  </div>
</template>
