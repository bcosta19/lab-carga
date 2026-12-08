<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { sendJson, errorMessage, fetchJson } from '../api';
import { formatList, formatMs, formatNumber, formatDate } from '../format';
import type { Run, ScenarioReport, LevelReport, Report } from '../types';
import BrailleChart from './BrailleChart.vue';

interface ConditionItem {
  condicao: string;
  contagem: number;
  ultima_data: string;
  descricao: string;
}

interface HistoryEntry {
  execucao: Run & { mensagem?: string };
  relatorio: Report;
  capacidade: Record<string, number>;
}

interface HistoryResponse {
  execucoes: HistoryEntry[] | null;
  referencia: string;
}

const props = defineProps<{ projectId: string }>();
const router = useRouter();
const baseUrl = `/api/projetos/${encodeURIComponent(props.projectId)}`;
const conditions = ref<ConditionItem[] | null>(null);
const selectedCondition = ref('');
const history = ref<HistoryResponse | null>(null);
const selectedIds = ref<string[]>([]);
const scenario = ref('');
const levelVus = ref(0);
const error = ref('');
const isLoading = ref(false);
const isSaving = ref(false);
let requestId = 0;

async function loadConditions() {
  error.value = '';
  try {
    const res = await fetchJson<{ condicoes: ConditionItem[] | null }>(`${baseUrl}/condicoes`);
    conditions.value = formatList(res.condicoes);
    if (!conditions.value.some((c) => c.condicao === selectedCondition.value)) {
      selectedCondition.value = conditions.value[0]?.condicao ?? '';
    }
    if (!selectedCondition.value) history.value = null;
  } catch (err) {
    error.value = errorMessage(err);
  }
}

async function loadHistory() {
  const currentReq = ++requestId;
  selectedIds.value = [];
  history.value = null;
  if (!selectedCondition.value) return;
  isLoading.value = true;
  error.value = '';
  try {
    const res = await fetchJson<HistoryResponse>(
      `${baseUrl}/historico?condicao=${encodeURIComponent(selectedCondition.value)}`,
    );
    if (currentReq === requestId) history.value = res;
  } catch (err) {
    if (currentReq === requestId) error.value = errorMessage(err);
  } finally {
    if (currentReq === requestId) isLoading.value = false;
  }
}

watch(selectedCondition, loadHistory);

const entries = computed(() => formatList(history.value?.execucoes));
const scenarioOf = (item: HistoryEntry) =>
  formatList(item.relatorio?.cenarios).find((c) => c.nome === scenario.value);

const scenarios = computed(() => {
  const names = entries.value.flatMap((i) => formatList(i.relatorio?.cenarios).map((c) => c.nome));
  return [...new Set(names)];
});

watch(
  scenarios,
  (names) => {
    if (!names.includes(scenario.value)) scenario.value = names[0] ?? '';
  },
  { immediate: true },
);

const levels = computed(() => {
  const vus = entries.value.flatMap((i) => formatList(scenarioOf(i)?.niveis).map((n) => n.vus));
  return [...new Set(vus)].sort((a, b) => a - b);
});

watch(
  levels,
  (vals) => {
    if (!vals.includes(levelVus.value)) levelVus.value = vals[0] ?? 0;
  },
  { immediate: true },
);

function capacityOf(item: HistoryEntry, sc: ScenarioReport) {
  return item.capacidade?.[sc.nome] ?? sc.capacidade;
}

const chronological = computed(() => [...entries.value].reverse());
const capacityPoints = computed(() =>
  chronological.value.flatMap((item) => {
    const sc = scenarioOf(item);
    return sc ? [capacityOf(item, sc)] : [];
  }),
);

const p95Points = computed(() =>
  chronological.value.flatMap((item) => {
    const lvl = formatList(scenarioOf(item)?.niveis).find((n) => n.vus === levelVus.value);
    return lvl ? [lvl.p95] : [];
  }),
);

const maxCapacity = computed(() => Math.max(0, ...capacityPoints.value));
const maxP95 = computed(() => Math.max(0, ...p95Points.value));

const isBaseline = (id: string) => history.value?.referencia === id;
const isSelectionLocked = (id: string) => selectedIds.value.length >= 6 && !selectedIds.value.includes(id);
const canCompare = computed(() => selectedIds.value.length >= 2 && selectedIds.value.length <= 6);

function conditionLabel(c: ConditionItem) {
  return `${c.descricao} — ${c.contagem} teste(s), último em ${formatDate(c.ultima_data)} (${c.condicao.slice(0, 16)})`;
}

function versionLabel(run: HistoryEntry['execucao']) {
  const commit = run.commit ? `@${run.commit.slice(0, 7)}` : '';
  return `${run.branch || 'zip'}${commit}`;
}

function levelSummary(lvl: LevelReport) {
  return `${lvl.vus} usuários: p95 ${formatMs(lvl.p95)}, ${formatNumber(lvl.req_s, 1)} req/s, ${formatNumber(lvl.erros_pct, 1)}% erros`;
}

function retry() {
  if (conditions.value && selectedCondition.value) void loadHistory();
  else void loadConditions();
}

async function toggleBaseline(id: string) {
  isSaving.value = true;
  error.value = '';
  try {
    const path = `${baseUrl}/referencias/${encodeURIComponent(selectedCondition.value)}`;
    if (history.value?.referencia === id) await sendJson('DELETE', path);
    else await sendJson('PUT', path, { execucao: id });
    await loadHistory();
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    isSaving.value = false;
  }
}

function compareSelected() {
  const ids = [...selectedIds.value];
  const refId = history.value?.referencia;
  if (refId && ids.includes(refId)) ids.unshift(...ids.splice(ids.indexOf(refId), 1));
  void router.push({ path: '/comparar', query: { id: ids } });
}

void loadConditions();
</script>

<template>
  <section aria-labelledby="history-title">
    <h2 id="history-title">Histórico por condição</h2>
    <p class="muted small">Compare versões executadas com a mesma configuração e máquina.
      A referência é a primeira versão na comparação.</p>
    <p v-if="error" class="error" role="alert">
      {{ error }} <button
        type="button"
        class="btn secondary small"
        @click="retry"
      >Tentar novamente</button>
    </p>
    <p v-if="conditions === null && !error" class="muted">Carregando condições…</p>
    <p v-else-if="conditions && !conditions.length" class="muted">Ainda não há condições de teste para este projeto.</p>
    <template v-else-if="conditions?.length">
      <label for="history-condition" class="text-[13px] font-medium">Condição</label>
      <select id="history-condition" v-model="selectedCondition">
        <option v-for="c in conditions" :key="c.condicao" :value="c.condicao">{{ conditionLabel(c) }}</option>
      </select>
      <p v-if="isLoading" class="muted" role="status">Carregando histórico…</p>
      <template v-else-if="history">
        <p v-if="!entries.length" class="muted">Não há testes concluídos nesta condição.</p>
        <template v-else>
          <div v-if="scenarios.length" class="flex flex-wrap gap-4 my-4">
            <label class="grid gap-1 text-[13px] font-medium">Cenário <select v-model="scenario">
              <option v-for="c in scenarios" :key="c" :value="c">{{ c }}</option>
            </select></label>
            <label class="grid gap-1 text-[13px] font-medium">Nível para p95 <select v-model.number="levelVus">
              <option v-for="n in levels" :key="n" :value="n">{{ n }} usuários</option>
            </select></label>
          </div>
          <div v-if="scenarios.length" class="grid grid-cols-[repeat(auto-fit,minmax(240px,1fr))] gap-5 my-4">
            <div>
              <h3 class="m-0 mb-2">Capacidade (usuários)</h3>
              <BrailleChart
                :values="capacityPoints"
                :filled="false"
                label="Capacidade por versão, da mais antiga à mais recente"
              />
              <p class="muted small">Mais antiga → mais recente; máximo {{ maxCapacity }} usuários.</p>
            </div>
            <div>
              <h3 class="m-0 mb-2">p95 ({{ levelVus }} usuários)</h3>
              <BrailleChart
                :values="p95Points"
                :filled="false"
                label="p95 por versão, da mais antiga à mais recente"
              />
              <p class="muted small">Mais antiga → mais recente; máximo {{ formatMs(maxP95) }}.
                Versões sem este nível são omitidas.</p>
            </div>
          </div>
          <div class="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>Selecionar</th>
                  <th>Versão</th>
                  <th>Quem</th>
                  <th>Quando</th>
                  <th>Capacidade e resultados</th>
                  <th>Referência</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in entries" :key="item.execucao.id">
                  <td>
                    <input
                      v-model="selectedIds"
                      type="checkbox"
                      :value="item.execucao.id"
                      :disabled="isSelectionLocked(item.execucao.id)"
                      :aria-label="`Selecionar ${item.execucao.id}`"
                    >
                  </td>
                  <td>
                    <RouterLink :to="`/execucoes/${encodeURIComponent(item.execucao.id)}`">
                      <code>{{ versionLabel(item.execucao) }}</code>
                    </RouterLink>
                    <span
                      v-if="item.execucao.mensagem"
                      class="block font-mono text-[11.5px] leading-[1.6] text-muted whitespace-nowrap"
                    >{{ item.execucao.mensagem }}</span>
                  </td>
                  <td>{{ item.execucao.solicitante }}</td>
                  <td>{{ formatDate(item.execucao.criada_em) }}</td>
                  <td>
                    <div v-for="c in formatList(item.relatorio?.cenarios)" :key="c.nome">
                      <b>{{ c.nome }}</b>: {{ capacityOf(item, c) }} usuários <span
                        v-for="n in formatList(c.niveis)"
                        :key="n.vus"
                        class="block font-mono text-[11.5px] leading-[1.6] text-muted whitespace-nowrap"
                      >{{ levelSummary(n) }}</span>
                    </div>
                  </td>
                  <td>
                    <span v-if="isBaseline(item.execucao.id)" aria-label="Referência">★ </span>
                    <button
                      type="button"
                      class="btn secondary small"
                      :disabled="isSaving"
                      @click="toggleBaseline(item.execucao.id)"
                    >{{ isBaseline(item.execucao.id) ? 'Remover referência' : 'Marcar como referência' }}</button>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <p>
            <button
              type="button"
              class="btn"
              :disabled="!canCompare"
              @click="compareSelected"
            >Comparar selecionadas ({{ selectedIds.length }}/6)</button> <span
              class="muted small"
            >Selecione de 2 a 6 testes.</span>
          </p>
        </template>
      </template>
    </template>
  </section>
</template>
