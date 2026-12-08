<script setup lang="ts">
import { computed, onUnmounted, ref, shallowRef, watch, watchEffect } from 'vue';
import { useRouter } from 'vue-router';
import Stages from '../components/Stages.vue';
import LogViewer from '../components/LogViewer.vue';
import ReportView from '../components/ReportView.vue';
import RunStatus from '../components/RunStatus.vue';
import LiveBanner from '../components/LiveBanner.vue';
import { sendJson, errorMessage, fetchJson } from '../api';
import { currentUser } from '../auth';
import {
  formatList,
  formatMs,
  formatLevels,
  formatScenarios,
  formatNumber,
  calculateProgress,
  formatDate,
  levelLabel,
} from '../format';
import { now } from '../clock';
import { setPageTitle } from '../title';
import { PROFILES, SITUATIONS, levelUnit } from '../load';
import type { RepoBranch, StateEvent, LogEvent, RunPage } from '../types';

const props = defineProps<{ id: string }>();
const router = useRouter();

const pageData = shallowRef<RunPage | null>(null);
const error = ref('');
const actionError = ref('');
const isCanceling = ref(false);
const isLive = ref(false);
const loadCycle = ref(0);
const connectionText = ref('ao vivo');
const isDisconnected = ref(false);
const selectedOtherId = ref('');
const liveLogViewer = ref<InstanceType<typeof LogViewer> | null>(null);

type RunPageWithBaseline = RunPage & { projeto_id?: string; referencia?: string };
const contextData = ref<RunPageWithBaseline | null>(null);
const baselinePage = ref<RunPage | null>(null);
const baselineError = ref('');
const showRepeatPanel = ref(false);
const branches = ref<RepoBranch[] | null>(null);
const branchFilter = ref('');
const repeatRef = ref('');
const repeatCount = ref(1);
// Repeat until it reproduces: one attempt at a time, stopping when the condition shows up.
const repeatUntil = ref(false);
const untilMaxSeconds = ref(10);
const untilFatal = ref(true);
const untilErrors = ref(false);
const untilStuck = ref(true);
const repeatOptions = computed(() => (repeatUntil.value ? [3, 5, 10] : [1, 2, 3]));
watch(repeatUntil, (on) => {
  repeatCount.value = on ? 5 : 1;
});
const isRepeating = ref(false);
const repeatError = ref('');
const branchListEl = ref<HTMLElement | null>(null);

const visibleBranches = computed(() => {
  const term = branchFilter.value.trim().toLocaleLowerCase('pt-BR');
  return formatList(branches.value).filter((b) => b.nome.toLocaleLowerCase('pt-BR').includes(term));
});

const baselineComparisons = computed(() => {
  const current = pageData.value?.relatorio;
  const baseline = baselinePage.value?.relatorio;
  if (!current || !baseline) return [];
  return formatList(current.cenarios).flatMap((c) => {
    const baseSc = formatList(baseline.cenarios).find((b) => b.nome === c.nome);
    return formatList(c.niveis).flatMap((n) => {
      const prev = formatList(baseSc?.niveis).find((b) => b.vus === n.vus);
      if (!prev || prev.p95 <= 0) return [];
      const delta = ((n.p95 - prev.p95) / prev.p95) * 100;
      return [{ scenario: c.nome, vus: n.vus, p95: n.p95, delta }];
    });
  });
});

async function loadBaseline(p: RunPageWithBaseline) {
  contextData.value = p;
  baselinePage.value = null;
  baselineError.value = '';
  if (!p.referencia || p.referencia === p.execucao.id) return;
  try {
    baselinePage.value = await fetchJson<RunPage>(
      `/api/execucoes/${encodeURIComponent(p.referencia)}`,
    );
  } catch (err) {
    baselineError.value = errorMessage(err);
  }
}

async function toggleRepeatPanel() {
  showRepeatPanel.value = !showRepeatPanel.value;
  if (!showRepeatPanel.value || branches.value !== null || !contextData.value?.projeto_id) return;
  repeatError.value = '';
  try {
    const projId = encodeURIComponent(contextData.value.projeto_id);
    branches.value = await fetchJson<RepoBranch[]>(`/api/projetos/${projId}/branches`);
  } catch (err) {
    repeatError.value = errorMessage(err);
  }
}

function neighborIndex(current: number, step: number, total: number) {
  if (current < 0) return step > 0 ? 0 : total - 1;
  return Math.max(0, Math.min(total - 1, current + step));
}

function stepFromKey(key: string) {
  if (key === 'j' || key === 'ArrowDown') return 1;
  if (key === 'k' || key === 'ArrowUp') return -1;
  return 0;
}

function navigateBranches(event: KeyboardEvent) {
  if (event.ctrlKey || event.metaKey || event.altKey || event.isComposing) return;
  const inInput = event.target instanceof HTMLInputElement;
  if (inInput && event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
  const step = stepFromKey(event.key);
  if (!step) return;
  const buttons = branchListEl.value?.querySelectorAll<HTMLButtonElement>('button[data-branch]');
  if (!buttons?.length) return;
  event.preventDefault();
  event.stopPropagation();
  const current = Array.from(buttons).indexOf(document.activeElement as HTMLButtonElement);
  buttons[neighborIndex(current, step, buttons.length)]?.focus();
}

async function submitRepeat() {
  if (!repeatRef.value.trim() || isRepeating.value) return;
  repeatError.value = '';
  isRepeating.value = true;
  try {
    const res = await sendJson<{ execucoes: { id: string }[] }>(
      'POST',
      `/api/execucoes/${encodeURIComponent(props.id)}/repetir`,
      {
        ref: repeatRef.value.trim(),
        repeticoes: repeatCount.value,
        ate: repeatUntil.value
          ? {
              max_ms: untilMaxSeconds.value > 0 ? untilMaxSeconds.value * 1000 : undefined,
              erro_fatal: untilFatal.value,
              erros: untilErrors.value,
              presos: untilStuck.value,
            }
          : undefined,
      },
    );
    if (res.execucoes.length) {
      await router.push(`/execucoes/${encodeURIComponent(res.execucoes[0]!.id)}`);
    } else {
      repeatError.value = 'Nenhuma execução foi criada.';
    }
  } catch (err) {
    repeatError.value = errorMessage(err);
  } finally {
    isRepeating.value = false;
  }
}

let eventSource: EventSource | null = null;
let reloadTimer: number | undefined;

function closeStream() {
  eventSource?.close();
  eventSource = null;
}

async function loadRun() {
  try {
    const p = await fetchJson<RunPageWithBaseline>(`/api/execucoes/${props.id}`);
    closeStream();
    pageData.value = p;
    selectedOtherId.value = p.outras[0]?.id ?? '';
    isLive.value = p.execucao.ativa;
    loadCycle.value++;
    error.value = '';
    if (p.execucao.ativa) connectStream(p.log.pos);
    if (p.execucao.status === 'concluida') void loadBaseline(p);
    else contextData.value = p;
  } catch (err) {
    error.value = errorMessage(err);
  }
}

function connectStream(pos: number) {
  connectionText.value = 'ao vivo';
  isDisconnected.value = false;
  const es = new EventSource(`/api/execucoes/${props.id}/eventos?pos=${pos}`);
  eventSource = es;
  es.onopen = () => {
    connectionText.value = 'ao vivo';
    isDisconnected.value = false;
  };
  es.onerror = () => {
    connectionText.value = 'reconectando…';
    isDisconnected.value = true;
  };
  es.addEventListener('estado', (ev: MessageEvent<string>) => {
    const d = JSON.parse(ev.data) as StateEvent;
    if (pageData.value) {
      pageData.value = { ...pageData.value, execucao: d.execucao, posicao: d.posicao };
    }
  });
  es.addEventListener('log', (ev: MessageEvent<string>) => {
    const d = JSON.parse(ev.data) as LogEvent;
    liveLogViewer.value?.appendLines(formatList(d.linhas), d.cortado);
  });
  es.addEventListener('fim', () => {
    closeStream();
    connectionText.value = 'terminou, carregando o resultado…';
    isDisconnected.value = false;
    clearTimeout(reloadTimer);
    reloadTimer = window.setTimeout(loadRun, 600);
  });
}

async function cancelRun() {
  if (!confirm('Cancelar este teste? O ambiente será apagado.')) return;
  actionError.value = '';
  isCanceling.value = true;
  try {
    await sendJson('POST', `/api/execucoes/${props.id}/cancelar`);
  } catch (err) {
    actionError.value = errorMessage(err);
    isCanceling.value = false;
    return;
  }
  clearTimeout(reloadTimer);
  reloadTimer = window.setTimeout(loadRun, 500);
}

const canCancel = computed(() => {
  const run = pageData.value?.execucao;
  const u = currentUser.value;
  return !!run?.ativa && (u?.papel === 'admin' || (!!u && run.usuario_id === u.id));
});

const paramsSummary = computed(() => {
  const run = pageData.value?.execucao;
  if (!run) return '';
  const par = run.parametros;
  const scenarios = formatScenarios(par.cenarios);
  const profile = PROFILES.find((x) => x.id === (par.perfil || 'escada'))?.name ?? par.perfil;
  const situation = par.situacao ? ` (${SITUATIONS.find((x) => x.id === par.situacao)?.name ?? par.situacao})` : '';
  return `${scenarios} · ${profile}${situation} · ${formatLevels(par.niveis)} ${levelUnit(par.perfil ?? '')} · pedido por ${run.solicitante} · ${formatDate(run.criada_em)}`;
});

const rerunLink = computed(() => {
  const run = pageData.value?.execucao;
  return run ? `/envios/${run.envio}/configurar?base=${run.id}` : '';
});

type BaselineComparison = (typeof baselineComparisons.value)[number];
function describeComparison(c: BaselineComparison) {
  return `${c.scenario}, ${c.vus} ${levelUnit(pageData.value?.execucao.parametros.perfil ?? '')}: p95 ${formatMs(c.p95)},`;
}

// Same default noise band as the comparison page when the reference has no comparable repetitions.
const DEFAULT_NOISE_PCT = 10;

function deltaClass(c: BaselineComparison) {
  if (Math.abs(c.delta) < DEFAULT_NOISE_PCT) return '';
  return c.delta < 0 ? 'better' : 'worse';
}

function describeDelta(c: BaselineComparison) {
  const sign = c.delta > 0 ? '+' : '';
  let evaluation = 'pior';
  if (Math.abs(c.delta) < DEFAULT_NOISE_PCT) evaluation = 'empate';
  else if (c.delta < 0) evaluation = 'melhor';
  return `${sign}${formatNumber(c.delta, 1)}% vs referência (${evaluation})`;
}

type OtherRun = RunPage['outras'][number];
function otherRunLabel(o: OtherRun) {
  const version = `${o.branch || o.projeto}${o.commit ? '@' + o.commit.slice(0, 8) : ''}`;
  const verdict = o.veredito ? ` · ${levelLabel(o.veredito.nivel)}` : '';
  return `${version} · ${formatDate(o.criada_em)} · ${o.solicitante}${verdict}`;
}

function retryLoadBranches() {
  showRepeatPanel.value = false;
  void toggleRepeatPanel();
}

function compareWithSelected() {
  void router.push({ path: '/comparar', query: { id: [props.id, selectedOtherId.value] } });
}

watchEffect(() => {
  const p = pageData.value;
  if (!p) return;
  const run = p.execucao;
  if (!isLive.value) setPageTitle(run.projeto);
  else if (run.status === 'na_fila') setPageTitle(`⏳ ${run.projeto}`);
  else setPageTitle(`${calculateProgress(run.barra, now.value)}% · ${run.projeto}`);
});

onUnmounted(() => {
  closeStream();
  clearTimeout(reloadTimer);
});

watch(
  () => props.id,
  () => {
    showRepeatPanel.value = false;
    branches.value = null;
    void loadRun();
  },
  { immediate: true },
);
</script>

<template>
  <div v-if="error" class="error">{{ error }}</div>
  <p v-else-if="!pageData">Carregando o teste…</p>
  <template v-else>
    <ol v-if="!pageData.execucao.commit" class="steps">
      <li class="done">1. Enviar o projeto</li>
      <li class="done">2. Configurar o teste</li>
      <li class="current">3. Resultado</li>
    </ol>
    <div class="page-header">
      <div>
        <h1>{{ pageData.execucao.projeto }} <RunStatus :status="pageData.execucao.status" /></h1>
        <p class="muted small">{{ paramsSummary }}</p>
      </div>
      <div class="actions no-print">
        <a
          v-if="pageData.relatorio"
          class="btn"
          :href="`/execucoes/${pageData.execucao.id}/relatorio.html`"
          title="Arquivo HTML que abre sem o painel; bom para anexar ou enviar"
        >↓ Baixar relatório</a>
        <RouterLink
          v-if="!pageData.execucao.ativa"
          class="btn secondary"
          :to="rerunLink"
          title="Abre a configuração com os mesmos parâmetros deste teste"
        >Rodar de novo</RouterLink>
        <button
          v-if="pageData.execucao.status === 'concluida' && contextData?.projeto_id"
          type="button"
          class="btn secondary"
          :aria-expanded="showRepeatPanel"
          @click="toggleRepeatPanel"
        >Testar outra branch nas mesmas condições</button>
        <form v-if="canCancel" @submit.prevent="cancelRun">
          <button
            class="btn danger"
            :disabled="isCanceling"
          >{{ isCanceling ? 'Cancelando…' : 'Cancelar teste' }}</button>
        </form>
      </div>
    </div>
    <div v-if="actionError" class="error">Não foi possível cancelar: {{ actionError }}</div>
    <p v-if="pageData.execucao.repeticao" class="muted small">
      Repetição até reproduzir: tentativa {{ pageData.execucao.repeticao.tentativa }} de
      {{ pageData.execucao.repeticao.maximo }}<template v-if="pageData.execucao.repeticao.tentativa > 1">
        (série iniciada em <RouterLink :to="`/execucoes/${encodeURIComponent(pageData.execucao.repeticao.primeira)}`">{{
          pageData.execucao.repeticao.primeira }}</RouterLink>)</template>.
      <template v-if="pageData.execucao.repeticao.motivo">
        <b v-if="pageData.execucao.repeticao.reproduziu">Reproduziu:</b>
        {{ pageData.execucao.repeticao.motivo }}</template>
      <RouterLink
        v-if="pageData.execucao.repeticao.proxima"
        :to="`/execucoes/${encodeURIComponent(pageData.execucao.repeticao.proxima)}`"
      >Abrir próxima tentativa</RouterLink>
    </p>
    <section
      v-if="showRepeatPanel && pageData.execucao.status === 'concluida'"
      class="card no-print"
      aria-labelledby="repeat-title"
    >
      <h2 id="repeat-title">Testar outra branch nas mesmas condições</h2>
      <p class="muted small">Escolha uma branch, tag ou commit. Os parâmetros deste teste serão reutilizados.</p>
      <div class="max-w-[600px]" @keydown="navigateBranches">
        <label for="repeat-filter" class="block">Filtrar branches</label>
        <input id="repeat-filter" v-model="branchFilter" type="search" placeholder="Nome da branch">
        <div
          ref="branchListEl"
          class="max-h-[260px] overflow-auto border border-border rounded-[var(--radius-sm)] my-2 [&_p]:px-3"
        >
          <p v-if="branches === null && !repeatError" class="muted">Carregando branches…</p>
          <p v-else-if="branches && !visibleBranches.length" class="muted">Nenhuma branch encontrada.</p>
          <button
            v-for="b in visibleBranches"
            :key="b.nome"
            type="button"
            data-branch
            class="grid gap-[3px] w-full py-2.5 px-3 text-left font-inherit text-text border-0 border-b border-border cursor-pointer hover:bg-accent-light focus-visible:outline-2 focus-visible:outline-accent focus-visible:-outline-offset-2"
            :class="repeatRef === b.nome ? 'bg-accent-light' : 'bg-transparent'"
            :aria-pressed="repeatRef === b.nome"
            @click="repeatRef = b.nome"
          >
            <b>{{ b.nome }}</b>
            <span class="small"><code>{{ b.commit.slice(0, 7) }}</code> {{ b.mensagem }}</span>
            <span class="muted small">{{ b.autor }} <template v-if="b.data">· {{ formatDate(b.data) }}</template>
              · {{ b.pronto ? '✓ pronta' : b.verificada ? 'sem testes' : 'não verificada' }}</span>
          </button>
        </div>
      </div>
      <form class="flex items-end flex-wrap gap-3" @submit.prevent="submitRepeat">
        <label class="grid gap-1">Branch, tag ou SHA <input v-model="repeatRef" required placeholder="Nome ou commit"></label>
        <label class="grid gap-1">{{ repeatUntil ? 'Tentativas, no máximo' : 'Repetições' }} <select v-model.number="repeatCount">
          <option v-for="n in repeatOptions" :key="n" :value="n">{{ n }}</option>
        </select></label>
        <fieldset class="grid gap-1 basis-full m-0 p-0 border-0">
          <label class="flex items-center gap-2">
            <input v-model="repeatUntil" type="checkbox">
            Repetir até reproduzir: uma tentativa por vez, parando quando a condição aparecer
          </label>
          <div v-if="repeatUntil" class="flex flex-wrap items-center gap-x-4 gap-y-1 small">
            <label class="flex items-center gap-1.5">Algum acesso de pelo menos
              <input v-model.number="untilMaxSeconds" type="number" min="0" step="1" class="w-[5.5em]"> s</label>
            <label class="flex items-center gap-1.5"><input v-model="untilFatal" type="checkbox"> erro fatal do PHP</label>
            <label class="flex items-center gap-1.5"><input v-model="untilStuck" type="checkbox"> requisição ou processo PHP preso</label>
            <label class="flex items-center gap-1.5"><input v-model="untilErrors" type="checkbox"> qualquer erro HTTP</label>
          </div>
        </fieldset>
        <button
          class="btn"
          :disabled="isRepeating || !repeatRef.trim()"
        >{{ isRepeating ? 'Enfileirando…' : 'Enfileirar testes' }}</button>
      </form>
      <p v-if="repeatError" class="error" role="alert">
        {{ repeatError }} <button
          v-if="branches === null"
          type="button"
          class="btn secondary small"
          @click="retryLoadBranches"
        >Tentar carregar branches</button></p>
    </section>

    <div v-if="isLive">
      <div id="vivo"><LiveBanner :run="pageData.execucao" :position="pageData.posicao" /></div>
      <h2>Log ao vivo</h2>
      <LogViewer
        ref="liveLogViewer"
        :key="loadCycle"
        :log="pageData.log"
        is-live
        :connection-text="connectionText"
        :is-disconnected="isDisconnected"
      />
      <h2>Etapas</h2>
      <div class="card">
        <Stages :stages="pageData.execucao.etapas" />
      </div>
    </div>

    <template v-else-if="pageData.relatorio">
      <div v-if="pageData.execucao.erro" class="error"><b>O teste não terminou.</b> {{ pageData.execucao.erro }}
        O relatório abaixo cobre só as rodadas concluídas.</div>
      <ReportView :run="pageData.execucao" :report="pageData.relatorio">
        <template #after-summary>
          <section v-if="pageData.execucao.status === 'concluida' && contextData?.referencia" class="card no-print">
            <h2>Comparação com a referência</h2>
            <p v-if="contextData.referencia === pageData.execucao.id">Este teste é a referência desta condição. ★</p>
            <template v-else>
              <p v-if="baselineError" class="error" role="alert">Não foi possível carregar a referência:
                {{ baselineError }}</p>
              <p v-else-if="!baselinePage" class="muted">Carregando referência…</p>
              <template v-else>
                <p v-if="!baselineComparisons.length" class="muted">Não há níveis correspondentes para comparar o p95.</p>
                <ul v-else>
                  <li v-for="c in baselineComparisons" :key="`${c.scenario}-${c.vus}`">
                    {{ describeComparison(c) }}
                    <span class="delta" :class="deltaClass(c)">{{ describeDelta(c) }}</span>
                  </li>
                </ul>
                <p v-if="baselineComparisons.length" class="small muted">Empate: diferença menor que ±10%. A comparação
                  detalhada usa a faixa de ruído medida nas repetições, quando houver.</p>
                <RouterLink
                  class="btn secondary"
                  :to="{ path: '/comparar', query: { id: [contextData.referencia, pageData.execucao.id] } }"
                >Comparar com a referência</RouterLink>
              </template>
            </template>
          </section>
        </template>
      </ReportView>
      <div v-if="pageData.outras.length" class="card no-print">
        <h2>Comparar com outro teste</h2>
        <form class="flex gap-2 max-w-[640px]" @submit.prevent="compareWithSelected">
          <select v-model="selectedOtherId" aria-label="Teste para comparar">
            <option v-for="o in pageData.outras" :key="o.id" :value="o.id">{{ otherRunLabel(o) }}</option>
          </select>
          <button class="btn secondary">Comparar</button>
        </form>
      </div>
    </template>

    <template v-else>
      <div class="error [&_p]:m-0 [&_p]:mb-1.5">
        <p><b>O teste não terminou.</b> {{ pageData.execucao.erro }}</p>
        <p>Veja abaixo em qual etapa parou e confira os logs.</p>
        <div class="flex gap-2 flex-wrap mt-2.5">
          <RouterLink class="btn secondary" :to="rerunLink">Rodar de novo com outros parâmetros</RouterLink>
          <RouterLink
            v-if="contextData?.projeto_id"
            class="btn secondary"
            :to="`/projetos/${contextData.projeto_id}`"
          >Escolher outra versão no projeto</RouterLink>
          <RouterLink
            v-else
            class="btn secondary"
            :to="{ path: '/novo', query: { projeto: pageData.execucao.projeto } }"
          >Enviar uma nova versão do projeto</RouterLink>
        </div>
      </div>
      <div class="card">
        <Stages :stages="pageData.execucao.etapas" />
      </div>
    </template>

    <div v-if="!isLive" class="no-print">
      <details
        v-if="pageData.log_app"
        class="[&>summary]:border-b [&>summary]:border-border"
        :open="!pageData.relatorio"
      >
        <summary>Log da aplicação (Laravel, nginx, PHP)</summary>
        <LogViewer :key="loadCycle" :log="pageData.log_app" is-app />
      </details>
      <details
        class="[&>summary]:border-b [&>summary]:border-border"
        :open="!pageData.relatorio && !pageData.log_app"
      >
        <summary>Log do teste</summary>
        <LogViewer :key="loadCycle" :log="pageData.log" />
      </details>
    </div>
  </template>
</template>
