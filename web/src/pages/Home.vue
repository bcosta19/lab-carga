<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { errorMessage, fetchJson } from '../api';
import { useShortcuts } from '../shortcuts';
import { formatList, formatLevels, formatScenarios, calculateProgress, formatDate, formatRelative } from '../format';
import { now, useInterval } from '../clock';
import type { Run } from '../types';
import Box from '../components/Box.vue';
import Tooltip from '../components/Tooltip.vue';
import Badge from '../components/Badge.vue';
import RunStatus from '../components/RunStatus.vue';

const route = useRoute();
const router = useRouter();
const runs = ref<Run[] | null>(null);
const error = ref('');
const checkedIds = reactive(new Set<string>());

async function reload() {
  try {
    runs.value = formatList((await fetchJson<{ execucoes: Run[] | null }>('/api/execucoes')).execucoes);
    error.value = '';
  } catch (err) {
    error.value = errorMessage(err);
  }
}

void reload();

const hasActiveRun = computed(() => formatList(runs.value).some((r) => r.ativa));
useInterval(() => (hasActiveRun.value ? 5000 : 30000), reload);

const ONE_WEEK_MS = 7 * 86400000;
const isWithinWeek = (r: Run) => now.value - Date.parse(r.terminada_em ?? r.criada_em) < ONE_WEEK_MS;

const summary = computed(() => {
  const list = formatList(runs.value);
  return {
    running: list.filter((r) => r.status === 'executando').length,
    queued: list.filter((r) => r.status === 'na_fila').length,
    weekDone: list.filter((r) => r.status === 'concluida' && isWithinWeek(r)).length,
    projects: new Set(list.map((r) => r.projeto)).size,
  };
});

type StatusFilter = 'todos' | 'andamento' | 'concluidos' | 'falha' | 'cancelados';
const statusOptions: [StatusFilter, string][] = [
  ['todos', 'Todos'],
  ['andamento', 'Em andamento'],
  ['concluidos', 'Concluídos'],
  ['falha', 'Com falha'],
  ['cancelados', 'Cancelados'],
];

const queryString = (v: unknown) => (typeof v === 'string' ? v : '');
const search = ref(queryString(route.query.busca));
const validStatus = statusOptions.some(([v]) => v === route.query.status);
const statusFilter = ref<StatusFilter>(
  validStatus ? (route.query.status as StatusFilter) : 'todos',
);
const projectFilter = ref(queryString(route.query.projeto));

watch([search, statusFilter, projectFilter], ([b, s, p]) => {
  const query: Record<string, string> = {};
  if (b) query.busca = b;
  if (s !== 'todos') query.status = s;
  if (p) query.projeto = p;
  void router.replace({ query });
});

const projectNames = computed(() => {
  const names = new Set(formatList(runs.value).map((r) => r.projeto));
  return [...names].sort((a, b) => a.localeCompare(b, 'pt-BR'));
});

const normalizeText = (s: string) =>
  s
    .normalize('NFD')
    .replace(/\p{Diacritic}/gu, '')
    .toLowerCase();

function matchesStatus(r: Run): boolean {
  switch (statusFilter.value) {
    case 'andamento':
      return r.ativa;
    case 'concluidos':
      return r.status === 'concluida';
    case 'falha':
      return r.status === 'falhou' || r.status === 'interrompida';
    case 'cancelados':
      return r.status === 'cancelada';
    default:
      return true;
  }
}

const visibleRuns = computed(() => {
  const term = normalizeText(search.value.trim());
  return formatList(runs.value).filter(
    (r) =>
      matchesStatus(r) &&
      (!projectFilter.value || r.projeto === projectFilter.value) &&
      (!term ||
        normalizeText([r.projeto, r.solicitante, ...formatList(r.parametros.cenarios)].join(' ')).includes(
          term,
        )),
  );
});

const isFiltering = computed(
  () => !!search.value.trim() || statusFilter.value !== 'todos' || !!projectFilter.value,
);
const searchInputEl = ref<HTMLInputElement | null>(null);
const tableEl = ref<HTMLElement | null>(null);

function moveRow(step: number) {
  const rows = tableEl.value?.querySelectorAll<HTMLElement>('tr[data-row]');
  if (!rows?.length) return;
  const current = Array.from(rows).indexOf(document.activeElement as HTMLElement);
  const start = step > 0 ? 0 : rows.length - 1;
  const next = current < 0 ? start : Math.max(0, Math.min(rows.length - 1, current + step));
  rows[next]?.focus();
}

function openFocusedRow() {
  const active = document.activeElement;
  if (
    active instanceof HTMLElement &&
    tableEl.value?.contains(active) &&
    active.matches('tr[data-row]')
  ) {
    active.querySelector<HTMLAnchorElement>('a')?.click();
  }
}

useShortcuts([
  { key: 'j', description: 'Próximo teste', action: () => moveRow(1) },
  { key: 'ArrowDown', description: 'Próximo teste', action: () => moveRow(1) },
  { key: 'k', description: 'Teste anterior', action: () => moveRow(-1) },
  { key: 'ArrowUp', description: 'Teste anterior', action: () => moveRow(-1) },
  { key: 'Enter', description: 'Abrir teste selecionado', action: openFocusedRow },
  { key: '/', description: 'Buscar testes', action: () => searchInputEl.value?.focus() },
]);

function clearFilters() {
  search.value = '';
  statusFilter.value = 'todos';
  projectFilter.value = '';
}

const selectedRuns = computed(() =>
  formatList(runs.value).filter((r) => r.veredito && checkedIds.has(r.id)),
);
const isSelectionFull = computed(() => selectedRuns.value.length >= 2);
const selectedLabel = computed(() =>
  selectedRuns.value.length === 1 ? '1 teste marcado' : '2 testes marcados',
);
const selectedDetail = computed(() => {
  if (selectedRuns.value.length === 1) return ' — marque mais um para comparar';
  return ` — ${selectedRuns.value.map((r) => `${r.projeto} (${formatDate(r.criada_em)})`).join(' e ')}`;
});

function checkTitle(id: string): string {
  if (checkedIds.has(id)) return 'Desmarcar';
  return isSelectionFull.value
    ? 'Já há dois testes marcados. Desmarque um para escolher este.'
    : 'Marcar para comparar';
}

function toggleCheck(id: string, checked: boolean) {
  if (checked) checkedIds.add(id);
  else checkedIds.delete(id);
}

function compareSelected() {
  if (selectedRuns.value.length !== 2) return;
  void router.push({ path: '/comparar', query: { id: selectedRuns.value.map((r) => r.id) } });
}

function openRun(r: Run, ev: MouseEvent) {
  if ((ev.target as HTMLElement).closest('a, button, input, label')) return;
  if (window.getSelection()?.toString()) return;
  const targetPath = `/execucoes/${r.id}`;
  if (ev.ctrlKey || ev.metaKey) window.open(router.resolve(targetPath).href, '_blank');
  else void router.push(targetPath);
}

const progressOf = (r: Run) => calculateProgress(r.barra, now.value);
const queueNote = computed(() =>
  summary.value.queued ? 'começam quando o atual terminar' : 'nada esperando',
);
const shortVersion = (r: Run) => `${r.branch ? `${r.branch}@` : ''}${r.commit?.slice(0, 7) ?? ''}`;
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Testes</h1>
      <p class="muted">Um teste roda por vez; os demais aguardam na fila.</p>
    </div>
  </div>
  <div v-if="error" class="error">{{ error }}</div>

  <template v-if="runs">
    <Box v-if="!runs.length" title="Nenhum teste ainda">
      <p class="max-w-[620px] mt-2.5 mx-auto mb-6">Cole o link do repositório Laravel: o laboratório monta o ambiente,
        roda o primeiro teste e repete a cada commit. O relatório mostra até quantos usuários a aplicação cumpre as
        metas e onde está o gargalo.</p>
      <div class="flex gap-2.5 justify-center flex-wrap">
        <RouterLink class="btn large" to="/novo">Testar um repositório</RouterLink>
        <RouterLink class="btn large secondary" :to="{ path: '/novo', query: { zip: '1' } }">Enviar um .zip</RouterLink>
      </div>
      <p class="small mt-[18px] text-center">
        <RouterLink to="/ajuda">Primeira vez? Veja como testar um projeto</RouterLink>
      </p>
    </Box>

    <template v-else>
      <div class="indicators">
        <Box title="Rodando agora">
          <div
            class="text-[34px] font-semibold leading-[1.1] tracking-[-0.04em] tabular-nums"
            :class="{ 'text-accent': summary.running }"
          >{{ summary.running }}</div>
        </Box>
        <Box title="Na fila">
          <div class="text-[34px] font-semibold leading-[1.1] tracking-[-0.04em] tabular-nums">{{ summary.queued }}</div>
          <div class="text-[12.5px] text-faint mt-1">{{ queueNote }}</div>
        </Box>
        <Box title="Concluídos em 7 dias">
          <div class="text-[34px] font-semibold leading-[1.1] tracking-[-0.04em] tabular-nums">{{ summary.weekDone }}</div>
        </Box>
        <Box title="Projetos testados">
          <div class="text-[34px] font-semibold leading-[1.1] tracking-[-0.04em] tabular-nums">{{ summary.projects }}</div>
        </Box>
      </div>

      <div class="list-filters">
        <input
          ref="searchInputEl"
          v-model="search"
          type="search"
          placeholder="Buscar testes"
          aria-label="Buscar testes"
        >
        <div class="pills" role="group" aria-label="Filtrar por situação">
          <button
            v-for="[v, label] in statusOptions"
            :key="v"
            type="button"
            :class="{ active: statusFilter === v }"
            :aria-pressed="statusFilter === v"
            @click="statusFilter = v"
          >{{ label }}</button>
        </div>
        <select v-if="projectNames.length > 1" v-model="projectFilter" aria-label="Filtrar por projeto">
          <option value="">Todos os projetos</option>
          <option v-for="n in projectNames" :key="n" :value="n">{{ n }}</option>
        </select>
        <span v-if="isFiltering" class="small muted">{{ visibleRuns.length }} de {{ runs.length }}</span>
      </div>

      <Box v-if="!visibleRuns.length">
        <p>Nenhum teste corresponde aos filtros.</p>
        <button type="button" class="btn secondary" @click="clearFilters">Limpar filtros</button>
      </Box>
      <div v-else ref="tableEl" class="table-wrap">
        <table>
          <tr>
            <th class="w-[1%]" title="Marque dois testes concluídos para comparar">Comparar</th>
            <th>Projeto</th>
            <th>Resultado <Tooltip metric="veredito" /></th>
            <th>Usuários <Tooltip metric="usuarios" /></th>
            <th>Quem</th>
            <th>Quando</th>
            <th>Status</th>
          </tr>
          <tr
            v-for="r in visibleRuns"
            :key="r.id"
            class="clickable [&_td_b]:font-medium"
            data-row
            tabindex="0"
            @click="openRun(r, $event)"
          >
            <td>
              <label
                v-if="r.veredito"
                class="inline-flex p-1.5 -m-1.5 cursor-pointer has-[input:disabled]:cursor-not-allowed"
                :title="checkTitle(r.id)"
              >
                <input
                  type="checkbox"
                  :checked="checkedIds.has(r.id)"
                  :disabled="isSelectionFull && !checkedIds.has(r.id)"
                  aria-label="Marcar para comparar"
                  @change="toggleCheck(r.id, ($event.target as HTMLInputElement).checked)"
                >
              </label>
            </td>
            <td>
              <RouterLink :to="`/execucoes/${r.id}`"><b>{{ r.projeto }}</b></RouterLink>
              <br>
              <code v-if="r.commit" class="font-mono text-[11.5px] leading-[1.6] text-muted">{{ shortVersion(r) }}</code>
              <br v-if="r.commit">
              <span
                class="font-mono text-[11.5px] leading-[1.6] text-faint"
                :title="formatList(r.parametros.cenarios).join(', ')"
              >{{ formatScenarios(r.parametros.cenarios) }}</span>
            </td>
            <td>
              <template v-if="r.veredito">
                <Badge :level="r.veredito.nivel" />
                <br>
                <span class="small">{{ r.veredito.titulo }}</span>
              </template>
              <span v-else class="muted">–</span>
            </td>
            <td class="mono">{{ formatLevels(r.parametros.niveis) }}</td>
            <td class="small">{{ r.solicitante }}</td>
            <td class="small" :title="formatDate(r.criada_em)">{{ formatRelative(r.criada_em, now) }}</td>
            <td>
              <RunStatus :status="r.status" />
              <template v-if="r.status === 'executando'">
                <div class="mini-progress"><b :style="{ width: progressOf(r) + '%' }"></b></div>
                <span class="small muted">{{ progressOf(r) }}%</span>
              </template>
            </td>
          </tr>
        </table>
      </div>
      <p v-if="!selectedRuns.length && visibleRuns.length > 1" class="small muted">
        Marque dois testes concluídos na coluna <b>Comparar</b> para ver as diferenças lado a lado.
      </p>

      <div v-if="selectedRuns.length" class="sticky-bar" role="region" aria-label="Comparação">
        <span>
          <b>{{ selectedLabel }}</b>
          <span class="small text-muted">{{ selectedDetail }}</span>
        </span>
        <span class="flex gap-2">
          <button type="button" class="btn ghost" @click="checkedIds.clear()">Limpar</button>
          <button type="button" class="btn" :disabled="selectedRuns.length !== 2" @click="compareSelected">Comparar</button>
        </span>
      </div>
    </template>
  </template>
  <p v-else-if="!error">Carregando…</p>
</template>
