<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import Box from '../components/Box.vue';
import BrailleChart from '../components/BrailleChart.vue';
import Meter from '../components/Meter.vue';
import AnimatedNumber from '../components/AnimatedNumber.vue';
import { useShortcuts } from '../shortcuts';
import { formatBytes, formatDuration, calculateProgress, formatRelative } from '../format';
import type { ProgressBar, SavedRun } from '../types';

interface CpuGroup {
  nucleos: number[] | null;
  media: number;
}

interface ContainerSample {
  id: string;
  nome: string;
  servico: string;
  cpu_percentual: number;
  memoria_usada: number;
  memoria_limite: number;
  memoria_percentual: number;
  limite_cpu: number;
}

interface MonitorSample {
  em: string;
  cpu: {
    total: number;
    nucleos: { id: number; percentual: number }[] | null;
    sistema: CpuGroup;
    alvo: CpuGroup;
    gerador: CpuGroup;
  };
  memoria: {
    total: number;
    usada: number;
    disponivel: number;
    percentual: number;
    swap: { total: number; usada: number; percentual: number };
  };
  disco: {
    caminho: string;
    total: number;
    usado: number;
    livre: number;
    percentual: number;
    leitura_bps: number;
    escrita_bps: number;
  };
  rede: { recebido_bps: number; enviado_bps: number };
  carga: number[];
  uptime_s: number;
  containers: ContainerSample[] | null;
  k6: {
    ativo: boolean;
    rodando: boolean;
    vus: number;
    req_por_segundo: number;
    duracao_ms: number;
    duracao_medida: string;
    falha_percentual: number;
  };
  avisos?: string[];
}

interface HostInfo {
  hostname: string;
  so: string;
  kernel: string;
  modelo_cpu: string;
  nucleos: number;
  memoria_total: number;
  versao: string;
  commit: string;
  data: string;
}

interface MonitorState {
  atual: {
    execucao: SavedRun;
    barra: ProgressBar;
    progresso: number;
    etapa_indice: number;
    etapa_total: number;
    restante_s: number;
  } | null;
  fila: { execucao: SavedRun; posicao: number }[] | null;
}

const panels = ['CPU', 'Memória, disco e rede', 'Teste em execução', 'Containers', 'Fila', 'Versão'];
const visiblePanels = ref<boolean[]>(loadVisibility());

function loadVisibility(): boolean[] {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem('lab-monitor-caixas') || 'null');
    if (Array.isArray(saved)) {
      return panels.map((_, i) => (typeof saved[i] === 'boolean' ? saved[i] : true));
    }
  } catch {
    // Ignore storage errors
  }
  return panels.map(() => true);
}

function togglePanel(i: number) {
  visiblePanels.value[i] = !visiblePanels.value[i];
  try {
    localStorage.setItem('lab-monitor-caixas', JSON.stringify(visiblePanels.value));
  } catch {
    // Ignore storage errors
  }
}

const sortBy = ref<'name' | 'cpu' | 'memory'>('cpu');
useShortcuts([
  ...panels.map((name, i) => ({
    key: String(i + 1),
    description: `Mostrar ou esconder ${name}`,
    action: () => togglePanel(i),
  })),
  { key: 'n', description: 'Ordenar containers por nome', action: () => (sortBy.value = 'name') },
  { key: 'c', description: 'Ordenar containers por CPU', action: () => (sortBy.value = 'cpu') },
  { key: 'v', description: 'Ordenar containers por memória', action: () => (sortBy.value = 'memory') },
]);

const hostInfo = ref<HostInfo | null>(null);
const sampleHistory = ref<MonitorSample[]>([]);
const monitorState = ref<MonitorState | null>(null);
const connectionState = ref<'connecting' | 'connected' | 'reconnecting'>('connecting');
const currentTime = ref(Date.now());

const latestSample = computed(() => sampleHistory.value[sampleHistory.value.length - 1]);
const activeRun = computed(() => monitorState.value?.atual);
const currentStage = computed(() =>
  activeRun.value?.execucao.etapas?.find((e) => e.status === 'rodando'),
);
const activeProgress = computed(() => {
  if (!activeRun.value) return 0;
  return Math.max(0, Math.min(100, calculateProgress(activeRun.value.barra, currentTime.value)));
});

const sortedContainers = computed(() =>
  [...(latestSample.value?.containers ?? [])].sort((a, b) => {
    if (sortBy.value === 'name') return a.nome.localeCompare(b.nome);
    const diff =
      sortBy.value === 'cpu'
        ? b.cpu_percentual - a.cpu_percentual
        : b.memoria_percentual - a.memoria_percentual;
    return diff || a.nome.localeCompare(b.nome);
  }),
);

const connectionLabels = {
  connected: 'Ao vivo',
  reconnecting: 'Reconectando…',
  connecting: 'Conectando…',
};
const connectionLabel = computed(() => connectionLabels[connectionState.value]);
const loadAverage = computed(
  () => latestSample.value?.carga.map((n) => n.toFixed(2)).join(' / ') ?? '',
);

const cpuGroups = computed(() => {
  const cpu = latestSample.value?.cpu;
  if (!cpu) return [];
  return [
    { name: 'sistema', avg: cpu.sistema.media },
    { name: 'ambiente', avg: cpu.alvo.media },
    { name: 'k6', avg: cpu.gerador.media },
  ];
});

const memoryDetail = computed(() => {
  const mem = latestSample.value?.memoria;
  if (!mem) return '';
  return `${formatBytes(mem.usada)} / ${formatBytes(mem.total)} · ${formatBytes(mem.disponivel)} disponíveis`;
});

const swapDetail = computed(() => {
  const swap = latestSample.value?.memoria.swap;
  return swap ? `${formatBytes(swap.usada)} / ${formatBytes(swap.total)}` : '';
});

const diskDetail = computed(() => {
  const disk = latestSample.value?.disco;
  if (!disk) return '';
  return (
    `${disk.caminho} · ${formatBytes(disk.usado)} / ${formatBytes(disk.total)}` +
    ` · leitura ${formatRate(disk.leitura_bps)} · escrita ${formatRate(disk.escrita_bps)}`
  );
});

const round1 = (val: number) => Math.round(val * 10) / 10;
const formatRate = (val: number) => `${formatBytes(val)}/s`;
const extractSeries = (fn: (a: MonitorSample) => number) => sampleHistory.value.map(fn);
const extractK6Series = (field: 'req_por_segundo' | 'duracao_ms' | 'falha_percentual') =>
  extractSeries((a) => (a.k6.ativo ? a.k6[field] : 0));

const hasVersion = (run: SavedRun) => !!(run.branch || run.commit);
const formatVersion = (run: SavedRun) => {
  const sep = run.branch && run.commit ? '@' : '';
  return `${run.branch ?? ''}${sep}${run.commit?.slice(0, 7) ?? ''}`;
};
const formatCpuLimit = (c: ContainerSample) => (c.limite_cpu ? `${c.limite_cpu} CPU` : 'sem limite');
const formatContainerMemory = (c: ContainerSample) =>
  `${formatBytes(c.memoria_usada)} / ${formatBytes(c.memoria_limite)} (${round1(c.memoria_percentual)}%)`;

let eventSource: EventSource | undefined;
let clockInterval: ReturnType<typeof setInterval>;

function parseEvent<T>(ev: Event): T {
  return JSON.parse((ev as MessageEvent).data) as T;
}

onMounted(() => {
  clockInterval = setInterval(() => {
    currentTime.value = Date.now();
  }, 1000);
  eventSource = new EventSource('/api/aovivo');
  eventSource.onopen = () => {
    connectionState.value = 'connected';
  };
  eventSource.onerror = () => {
    connectionState.value = 'reconnecting';
  };
  eventSource.addEventListener('info', (ev) => {
    hostInfo.value = parseEvent<HostInfo>(ev);
  });
  eventSource.addEventListener('historico', (ev) => {
    sampleHistory.value = parseEvent<MonitorSample[] | null>(ev)?.slice(-300) ?? [];
  });
  eventSource.addEventListener('amostra', (ev) => {
    const incoming = parseEvent<MonitorSample>(ev);
    if (sampleHistory.value[sampleHistory.value.length - 1]?.em === incoming.em) {
      sampleHistory.value = [...sampleHistory.value.slice(0, -1), incoming];
    } else {
      sampleHistory.value = [...sampleHistory.value.slice(-299), incoming];
    }
  });
  eventSource.addEventListener('estado', (ev) => {
    monitorState.value = parseEvent<MonitorState>(ev);
  });
});

onUnmounted(() => {
  clearInterval(clockInterval);
  eventSource?.close();
});
</script>

<template>
  <div class="tabular-nums [&_.braille-chart]:my-[0.7rem]">
    <header class="flex justify-between items-baseline gap-3 flex-wrap">
      <div>
        <h1 class="m-0">Monitor ao vivo</h1>
        <p class="muted mt-1.5 mb-4 font-mono text-[12px] leading-[1.5]">
          {{ hostInfo?.hostname || 'Laboratório' }}<template v-if="hostInfo?.modelo_cpu"> · {{ hostInfo.modelo_cpu }}</template>
          <template v-if="hostInfo?.nucleos"> · {{ hostInfo.nucleos }} núcleos</template>
        </p>
      </div>
      <div class="status-pill" role="status">
        <span :class="['status-dot', { connected: connectionState === 'connected' }]" />{{ connectionLabel }}
      </div>
    </header>
    <div class="flex flex-wrap gap-1.5 m-0 mb-4" aria-label="Painéis do monitor">
      <button
        v-for="(name, i) in panels"
        :key="name"
        type="button"
        class="pill-toggle"
        :aria-pressed="visiblePanels[i]"
        @click="togglePanel(i)"
      >
        <kbd>{{ i + 1 }}</kbd> {{ name }}
      </button>
    </div>
    <p v-if="!latestSample" class="muted">Aguardando dados do monitor…</p>
    <template v-else>
      <div v-if="latestSample.avisos?.length" class="warning" role="status">{{ latestSample.avisos.join(' · ') }}</div>
      <div class="grid grid-cols-1 md:grid-cols-2 gap-3">
        <Box v-if="visiblePanels[0]" title="CPU" :shortcut="1" class="md:col-span-2">
          <div class="flex justify-between items-baseline gap-3 flex-wrap">
            <strong class="text-[34px] font-semibold leading-[1.1] tracking-[-0.04em] text-accent">
              <AnimatedNumber :value="latestSample.cpu.total" :decimals="1" suffix="%" />
            </strong>
            <span class="text-faint font-mono text-[11.5px] leading-[1.5]">carga {{ loadAverage }} · ligado há {{ formatDuration(latestSample.uptime_s * 1000) }}</span>
          </div>
          <BrailleChart
            :values="extractSeries((a) => a.cpu.total)"
            :max="100"
            :height="7"
            label="Histórico de uso total da CPU"
          />
          <div class="grid grid-cols-[repeat(auto-fit,minmax(190px,1fr))] gap-y-[0.45rem] gap-x-[1.4rem] pt-[0.2rem] pb-[0.8rem] border-b border-border">
            <Meter
              v-for="group in cpuGroups"
              :key="group.name"
              :label="group.name"
              :value="round1(group.avg)"
            />
          </div>
          <div class="grid grid-cols-[repeat(auto-fit,minmax(190px,1fr))] gap-y-[0.45rem] gap-x-[1.4rem] mt-[0.8rem]">
            <Meter
              v-for="core in latestSample.cpu.nucleos || []"
              :key="core.id"
              :label="`CPU ${core.id}`"
              :value="round1(core.percentual)"
            />
          </div>
        </Box>
        <Box v-if="visiblePanels[1]" title="Memória · disco · rede" :shortcut="2">
          <Meter label="Memória" :value="round1(latestSample.memoria.percentual)" />
          <p class="mt-[0.3rem] mb-[0.9rem] text-faint font-mono text-[11.5px] leading-[1.5]">{{ memoryDetail }}</p>
          <template v-if="latestSample.memoria.swap.total">
            <Meter label="Swap" :value="round1(latestSample.memoria.swap.percentual)" />
            <p class="mt-[0.3rem] mb-[0.9rem] text-faint font-mono text-[11.5px] leading-[1.5]">{{ swapDetail }}</p>
          </template>
          <Meter label="Disco" :value="round1(latestSample.disco.percentual)" />
          <p class="mt-[0.3rem] mb-[0.9rem] text-faint font-mono text-[11.5px] leading-[1.5]">{{ diskDetail }}</p>
          <div class="flex justify-between items-baseline gap-3 flex-wrap mt-[0.9rem] pt-[0.8rem] border-t border-border text-faint font-mono text-[11.5px] leading-[1.5]">
            <span>↓ {{ formatRate(latestSample.rede.recebido_bps) }}</span>
            <span>↑ {{ formatRate(latestSample.rede.enviado_bps) }}</span>
          </div>
          <BrailleChart
            :values="extractSeries((a) => a.rede.recebido_bps)"
            :height="4"
            label="Histórico de recebimento de rede"
          >
            <template #scale="{ max }">máx. ↓ {{ formatRate(max) }}</template>
          </BrailleChart>
          <BrailleChart
            :values="extractSeries((a) => a.rede.enviado_bps)"
            :height="4"
            mirrored
            label="Histórico de envio de rede"
            style="--terminal-gradient: var(--temp-gradient)"
          >
            <template #scale="{ max }">máx. ↑ {{ formatRate(max) }}</template>
          </BrailleChart>
        </Box>
        <Box v-if="visiblePanels[2]" title="Teste em execução" :shortcut="3">
          <template v-if="activeRun">
            <div class="flex justify-between items-baseline gap-3 flex-wrap">
              <RouterLink :to="`/execucoes/${activeRun.execucao.id}`"><b>{{ activeRun.execucao.projeto }}</b></RouterLink>
              <span class="text-faint font-mono text-[11.5px] leading-[1.5]">
                {{ activeRun.execucao.solicitante }}<template v-if="hasVersion(activeRun.execucao)">
                  · <code>{{ formatVersion(activeRun.execucao) }}</code>
                </template>
              </span>
            </div>
            <p>
              <span class="spinner" aria-hidden="true">◌</span> {{ currentStage?.nome || 'Preparando execução' }}
              <span class="muted">({{ activeRun.etapa_indice }}/{{ activeRun.etapa_total }})</span>
            </p>
            <Meter label="Progresso" :value="activeProgress" />
            <p class="mt-[0.3rem] mb-[0.9rem] text-faint font-mono text-[11.5px] leading-[1.5]">
              Tempo restante estimado: {{ formatDuration(activeRun.restante_s * 1000) }}
            </p>
          </template>
          <p v-else class="muted">Nenhum teste em execução.</p>
          <template v-if="latestSample.k6.ativo">
            <div class="flex flex-wrap gap-[1.6rem] mt-4 mb-2 text-[24px] font-semibold tracking-[-0.03em] leading-[1.15]">
              <div>
                <AnimatedNumber :value="latestSample.k6.req_por_segundo" :decimals="1" />
                <small class="block mt-1 text-faint font-mono text-[10px] font-medium leading-[1.4] uppercase tracking-[0.08em]">req/s</small>
              </div>
              <div>
                <AnimatedNumber :value="latestSample.k6.duracao_ms" :decimals="1" />
                <small class="block mt-1 text-faint font-mono text-[10px] font-medium leading-[1.4] uppercase tracking-[0.08em]">{{ latestSample.k6.duracao_medida }} · ms</small>
              </div>
              <div>
                <AnimatedNumber :value="latestSample.k6.falha_percentual" :decimals="1" suffix="%" />
                <small class="block mt-1 text-faint font-mono text-[10px] font-medium leading-[1.4] uppercase tracking-[0.08em]">erros</small>
              </div>
              <div>
                <AnimatedNumber :value="latestSample.k6.vus" />
                <small class="block mt-1 text-faint font-mono text-[10px] font-medium leading-[1.4] uppercase tracking-[0.08em]">usuários ativos</small>
              </div>
            </div>
            <div class="grid grid-cols-[repeat(auto-fit,minmax(130px,1fr))] gap-[0.8rem]">
              <div>
                <span class="text-faint font-mono text-[11.5px] leading-[1.5]">Requisições/s</span>
                <BrailleChart
                  :values="extractK6Series('req_por_segundo')"
                  :width="32"
                  :height="3"
                  label="Histórico de requisições por segundo"
                />
              </div>
              <div>
                <span class="text-faint font-mono text-[11.5px] leading-[1.5]">Duração (ms)</span>
                <BrailleChart
                  :values="extractK6Series('duracao_ms')"
                  :width="32"
                  :height="3"
                  label="Histórico da duração das requisições"
                />
              </div>
              <div>
                <span class="text-faint font-mono text-[11.5px] leading-[1.5]">Erros (%)</span>
                <BrailleChart
                  :values="extractK6Series('falha_percentual')"
                  :max="100"
                  :width="32"
                  :height="3"
                  label="Histórico de erros"
                />
              </div>
            </div>
          </template>
          <p v-else-if="activeRun" class="muted">Aguardando métricas do k6.</p>
        </Box>
        <Box v-if="visiblePanels[3]" title="Containers" :shortcut="4" class="md:col-span-2">
          <div class="flex items-center gap-1.5 mb-2.5 text-faint font-mono text-[11.5px] leading-[1.5]">Ordenar:
            <button
              type="button"
              class="pill-toggle"
              :aria-pressed="sortBy === 'name'"
              @click="sortBy = 'name'"
            ><kbd>n</kbd> nome</button>
            <button
              type="button"
              class="pill-toggle"
              :aria-pressed="sortBy === 'cpu'"
              @click="sortBy = 'cpu'"
            ><kbd>c</kbd> CPU</button>
            <button
              type="button"
              class="pill-toggle"
              :aria-pressed="sortBy === 'memory'"
              @click="sortBy = 'memory'"
            ><kbd>v</kbd> memória</button>
          </div>
          <div class="overflow-x-auto">
            <table v-if="sortedContainers.length" class="w-full border-collapse text-left text-[13px] [&_th]:py-2 [&_th]:px-2.5 [&_th]:whitespace-nowrap [&_td]:py-2 [&_td]:px-2.5 [&_td]:whitespace-nowrap [&_td]:font-mono [&_td]:text-[12.5px]">
              <thead>
                <tr>
                  <th>Container</th>
                  <th>CPU / limite</th>
                  <th>Memória / limite</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="c in sortedContainers" :key="c.id">
                  <td>{{ c.nome }}</td>
                  <td>{{ round1(c.cpu_percentual) }}% / {{ formatCpuLimit(c) }}</td>
                  <td>{{ formatContainerMemory(c) }}</td>
                </tr>
              </tbody>
            </table>
            <p v-else class="muted">Nenhum container acompanhado.</p>
          </div>
        </Box>
        <Box v-if="visiblePanels[4]" title="Fila" :shortcut="5">
          <div class="overflow-x-auto">
            <table v-if="monitorState?.fila?.length" class="w-full border-collapse text-left text-[13px] [&_th]:py-2 [&_th]:px-2.5 [&_th]:whitespace-nowrap [&_td]:py-2 [&_td]:px-2.5 [&_td]:whitespace-nowrap [&_td]:font-mono [&_td]:text-[12.5px]">
              <thead>
                <tr>
                  <th>Posição</th>
                  <th>Projeto</th>
                  <th>Solicitante</th>
                  <th>Espera</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in monitorState.fila" :key="item.execucao.id">
                  <td>{{ item.posicao }}</td>
                  <td>
                    <RouterLink :to="`/execucoes/${item.execucao.id}`">{{ item.execucao.projeto }}</RouterLink>
                    <template v-if="hasVersion(item.execucao)">
                      · <code>{{ formatVersion(item.execucao) }}</code>
                    </template>
                  </td>
                  <td>{{ item.execucao.solicitante }}</td>
                  <td>{{ formatRelative(item.execucao.criada_em, currentTime) }}</td>
                </tr>
              </tbody>
            </table>
            <p v-else class="muted">Nenhum teste na fila.</p>
          </div>
        </Box>
        <Box v-if="visiblePanels[5]" title="Versão" :shortcut="6">
          <p>lab-carga {{ hostInfo?.versao || 'dev' }}<template v-if="hostInfo?.commit">
            · <code>{{ hostInfo.commit.slice(0, 7) }}</code>
          </template></p>
          <p v-if="hostInfo?.data" class="mt-[0.3rem] mb-[0.9rem] text-faint font-mono text-[11.5px] leading-[1.5]">
            Compilado em {{ hostInfo.data }}
          </p>
          <p v-if="hostInfo?.so || hostInfo?.kernel" class="mt-[0.3rem] mb-[0.9rem] text-faint font-mono text-[11.5px] leading-[1.5]">
            {{ hostInfo?.so }} {{ hostInfo?.kernel }}
          </p>
        </Box>
      </div>
    </template>
  </div>
</template>
