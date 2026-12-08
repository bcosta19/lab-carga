<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue';
import Box from './Box.vue';
import ReleaseContent, { type ReleaseBlock } from './ReleaseContent.vue';
import { errorMessage, fetchJson, sendJson } from '../api';

interface Release {
  tag: string;
  nome: string;
  publicada_em: string;
  url: string;
  com_binario: boolean;
}

interface Outcome {
  ok: boolean;
  versao: string;
  versao_anterior: string;
  erro?: string;
  em: string;
}

interface TestInfo {
  id: string;
  projeto: string;
  solicitante: string;
  posicao?: number;
}

interface UpdateStatus {
  versao: string;
  suporte: { ok: boolean; motivo?: string };
  ultima: Release | null;
  disponivel: boolean;
  erro_consulta?: string;
  preparada: boolean;
  preparando: boolean;
  agendada: { tag: string; por: string; desde: string } | null;
  aplicando: boolean;
  importacao_pendente: boolean;
  ultima_atualizacao: Outcome | null;
  notas: ReleaseBlock[];
  executando: TestInfo | null;
  fila: TestInfo[];
  drenando: boolean;
}

const status = ref<UpdateStatus | null>(null);
const error = ref('');
const notice = ref('');
// `restarting` hides the whole panel, so it wins over an action that is still in flight;
// `actionInFlight` remembers that action so the buttons stay disabled if the wait ends first.
type Phase = { kind: 'idle' } | { kind: 'busy' } | { kind: 'restarting'; actionInFlight: boolean };

const phase = ref<Phase>({ kind: 'idle' });
const isBusy = computed(() => phase.value.kind === 'busy');
const isRestarting = computed(() => phase.value.kind === 'restarting');
let startVersion = '';
let pollTimer: ReturnType<typeof setTimeout> | undefined;
let refreshTimer: ReturnType<typeof setInterval> | undefined;

async function load(verify = false) {
  try {
    status.value = await fetchJson<UpdateStatus>(`/api/servidor/atualizacao${verify ? '?verificar=1' : ''}`);
    startVersion ||= status.value.versao;
    error.value = '';
    if (status.value.versao !== startVersion) {
      window.location.assign('/servidor');
      return;
    }
    // The panel went away while an update was scheduled: it is restarting.
    if (isRestarting.value) return;
    if (status.value.aplicando) beginRestartWait();
  } catch (err) {
    if (status.value?.agendada || status.value?.aplicando) beginRestartWait();
    else error.value = errorMessage(err);
  }
}

load();
refreshTimer = setInterval(() => load(), 5000);
onBeforeUnmount(() => {
  clearTimeout(pollTimer);
  clearInterval(refreshTimer);
});

const formatDate = (iso: string) => {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString('pt-BR');
};
const versionLabel = (v: string) => (/^\d+\.\d+\.\d+$/.test(v) ? `v${v}` : v === 'dev' ? 'dev (compilação local)' : v);
const testBusy = computed(() => !!status.value && (!!status.value.executando || status.value.fila.length > 0));
const canAct = computed(
  () => !!status.value?.suporte.ok && !!status.value.disponivel && !!status.value.ultima?.com_binario && !status.value.importacao_pendente,
);

function beginAction() {
  phase.value = phase.value.kind === 'restarting' ? { kind: 'restarting', actionInFlight: true } : { kind: 'busy' };
}

function endAction() {
  phase.value = phase.value.kind === 'restarting' ? { kind: 'restarting', actionInFlight: false } : { kind: 'idle' };
}

async function run(action: () => Promise<void>) {
  beginAction();
  error.value = '';
  notice.value = '';
  try {
    await action();
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    endAction();
  }
  if (!isRestarting.value) await load();
}

const prepare = () =>
  run(async () => {
    const res = await sendJson<{ mensagem: string }>('POST', '/api/servidor/atualizacao/preparar', {
      tag: status.value?.ultima?.tag,
    });
    notice.value = res.mensagem;
  });

const verifyAgain = () => run(() => load(true));

async function apply(when: 'agora' | 'apos_teste') {
  const tag = status.value?.ultima?.tag;
  if (!tag) return;
  const question =
    when === 'agora'
      ? `Atualizar para ${tag} agora? O painel reinicia por alguns segundos; os testes na fila continuam depois.`
      : `Atualizar para ${tag} quando o teste atual terminar? Nenhum teste novo começa até lá; os da fila continuam depois do reinício.`;
  if (!window.confirm(question)) return;
  await run(async () => {
    const res = await sendJson<{ mensagem: string }>('POST', '/api/servidor/atualizacao/aplicar', { tag, quando: when });
    notice.value = res.mensagem;
    if (when === 'agora') beginRestartWait();
  });
}

const cancelSchedule = () =>
  run(async () => {
    await sendJson('DELETE', '/api/servidor/atualizacao/agendada');
    notice.value = 'Agendamento cancelado: a fila voltou a iniciar testes.';
  });

function beginRestartWait() {
  if (phase.value.kind === 'restarting') return;
  phase.value = { kind: 'restarting', actionInFlight: phase.value.kind === 'busy' };
  clearInterval(refreshTimer);
  waitForRestart(false, 0);
}

// Waits for the panel to go down and come back, then reloads onto the new version.
// If it comes back with the same version, the update was rolled back (or never started,
// when the connection merely blinked): show the current state again.
function waitForRestart(wentDown: boolean, upStreak: number) {
  pollTimer = setTimeout(async () => {
    let up = false;
    let current = '';
    try {
      const res = await fetch('/api/saude', { cache: 'no-store' });
      up = res.ok;
      if (up) current = ((await res.json()) as { versao: string }).versao;
    } catch {
      up = false;
    }
    if (up && current && current !== startVersion) {
      window.location.assign('/servidor');
      return;
    }
    const streak = up ? upStreak + 1 : 0;
    if (up && (wentDown || streak >= 3)) {
      phase.value = phase.value.kind === 'restarting' && phase.value.actionInFlight ? { kind: 'busy' } : { kind: 'idle' };
      refreshTimer = setInterval(() => load(), 5000);
      await load();
      return;
    }
    waitForRestart(wentDown || !up, streak);
  }, 2000);
}
</script>

<template>
  <Box title="Atualizar o laboratório">
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="notice" class="info-box" role="status">{{ notice }}</p>
    <p v-if="isRestarting" class="small" aria-live="polite">
      Atualizando… o painel reinicia sozinho e a página abre de novo na versão nova. Se a versão nova não subir, o
      laboratório volta sozinho para a anterior e esta tela mostra o resultado.
    </p>
    <template v-if="status && !isRestarting">
      <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 mt-0">
        <dt class="muted">Versão instalada</dt>
        <dd class="m-0">{{ versionLabel(status.versao) }}</dd>
        <template v-if="status.ultima">
          <dt class="muted">Última release</dt>
          <dd class="m-0">
            <a :href="status.ultima.url" target="_blank" rel="noopener noreferrer">{{ status.ultima.tag }}</a>
            <span class="muted"> publicada em {{ formatDate(status.ultima.publicada_em) }}</span>
            <span v-if="!status.disponivel" class="muted"> (você já está nela)</span>
          </dd>
        </template>
      </dl>

      <p v-if="!status.suporte.ok" class="info-box">{{ status.suporte.motivo }}</p>
      <template v-else>
        <p v-if="status.erro_consulta" class="warning" role="alert">{{ status.erro_consulta }}</p>
        <p v-else-if="!status.ultima" class="muted">Nenhuma release publicada neste repositório.</p>

        <div v-if="status.ultima_atualizacao" :class="status.ultima_atualizacao.ok ? 'info-box' : 'error'">
          <template v-if="status.ultima_atualizacao.ok">
            Última atualização: {{ versionLabel(status.ultima_atualizacao.versao_anterior) }} →
            v{{ status.ultima_atualizacao.versao }} em {{ formatDate(status.ultima_atualizacao.em) }}.
          </template>
          <template v-else>
            A atualização para v{{ status.ultima_atualizacao.versao }} falhou em
            {{ formatDate(status.ultima_atualizacao.em) }} e o laboratório voltou para
            {{ versionLabel(status.ultima_atualizacao.versao_anterior) }}: {{ status.ultima_atualizacao.erro }}
          </template>
        </div>

        <template v-if="status.ultima && status.disponivel">
          <h3>Novidades de {{ status.ultima.tag }}</h3>
          <ReleaseContent v-if="status.notas.length" :blocks="status.notas" />
          <p v-else class="muted">A release não traz notas.</p>

          <h3>Testes agora</h3>
          <p v-if="!testBusy" class="small">Nenhum teste em andamento nem na fila: dá para atualizar já.</p>
          <ul v-else class="small">
            <li v-if="status.executando">
              Em andamento:
              <RouterLink :to="`/execucoes/${status.executando.id}`">{{ status.executando.id }}</RouterLink>
              ({{ status.executando.projeto }}) de {{ status.executando.solicitante }}
            </li>
            <li v-for="t in status.fila" :key="t.id">
              Na fila, {{ t.posicao }}º:
              <RouterLink :to="`/execucoes/${t.id}`">{{ t.id }}</RouterLink>
              ({{ t.projeto }}) de {{ t.solicitante }}
            </li>
          </ul>

          <p v-if="status.importacao_pendente" class="warning">
            Há uma importação de estado preparada: aplique ou cancele a importação antes de atualizar.
          </p>
          <p v-if="!status.ultima.com_binario" class="warning">
            Esta release não traz o binário para esta máquina nem o checksums.txt; não dá para atualizar por aqui.
          </p>

          <div v-if="status.agendada" class="info-box" role="status">
            Atualização para {{ status.agendada.tag }} agendada por {{ status.agendada.por }}
            ({{ formatDate(status.agendada.desde) }}): nenhum teste novo começa e o painel atualiza quando o teste
            atual terminar. Os testes na fila continuam depois do reinício.
          </div>

          <p class="flex gap-2 flex-wrap mt-4">
            <template v-if="status.agendada">
              <button class="btn secondary" type="button" :disabled="isBusy || status.aplicando" @click="cancelSchedule">
                Cancelar agendamento
              </button>
            </template>
            <template v-else>
              <button
                v-if="!status.preparada"
                class="btn"
                type="button"
                :disabled="isBusy || status.preparando || !canAct"
                @click="prepare"
              >
                {{ status.preparando || isBusy ? 'Baixando e conferindo…' : 'Preparar ' + status.ultima.tag }}
              </button>
              <template v-else>
                <button class="btn danger" type="button" :disabled="isBusy || testBusy || !canAct" @click="apply('agora')">
                  Atualizar agora
                </button>
                <button class="btn secondary" type="button" :disabled="isBusy || !canAct" @click="apply('apos_teste')">
                  Atualizar quando o teste atual terminar
                </button>
              </template>
            </template>
          </p>
          <p v-if="status.preparada && testBusy && !status.agendada" class="small muted">
            "Atualizar agora" só vale com a fila vazia. Para esperar sem cancelar nada, use "Atualizar quando o teste
            atual terminar".
          </p>
        </template>
        <p class="flex gap-2 flex-wrap">
          <button class="btn secondary" type="button" :disabled="isBusy" @click="verifyAgain">Verificar de novo</button>
        </p>

        <p class="small muted">
          Preparar baixa o binário da release, confere o checksum e testa a versão, sem mexer no que está rodando.
          Ao atualizar, o laboratório faz um backup do banco (<code>pre-&lt;versão&gt;</code>), guarda o binário atual
          como <code>lab-carga.anterior</code> e reinicia no mesmo processo. Se a versão nova não conseguir subir, o
          laboratório volta sozinho para a anterior (e restaura o backup se o esquema do banco mudou). Os testes na
          fila continuam depois do reinício; um teste em andamento nunca é interrompido.
        </p>
      </template>
    </template>
  </Box>
</template>
