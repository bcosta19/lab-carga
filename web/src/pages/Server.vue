<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue';
import Box from '../components/Box.vue';
import DiagnosticsBox from '../components/DiagnosticsBox.vue';
import { errorMessage, fetchJson, sendJson } from '../api';
import StateMigrationBox from '../components/StateMigrationBox.vue';
import UpdateBox from '../components/UpdateBox.vue';
import { currentUser } from '../auth';

const isAdmin = computed(() => currentUser.value?.papel === 'admin');

interface BackupCopy {
  arquivo: string;
  tamanho: number;
  motivo: string;
  ok: boolean;
  erro: string;
  feito_em: string;
}

interface ServerStatus {
  versao: string;
  commit: string;
  compilado_em: string;
  iniciado_em: string;
  raiz: string;
  drenando: boolean;
  executando: string | null;
  na_fila: number;
  backup: {
    config: { intervalo: string; horarios: number; diarios: number; semanais: number; destino: string };
    copias: BackupCopy[];
  };
  usuarios_pendentes: number;
  relatos: { aguardando: number; com_erro: number };
  github: { origem: string; repositorio: string; login_github: string; erro: string } | null;
  docker: { tipo: string; total: string; ativos: string; tamanho: string; recuperavel: string }[];
}

const status = ref<ServerStatus | null>(null);
const error = ref('');
const backupError = ref('');
const backupNotice = ref('');
const isBackingUp = ref(false);

async function load() {
  if (!isAdmin.value) return;
  try {
    status.value = await fetchJson<ServerStatus>('/api/servidor');
    error.value = '';
  } catch (err) {
    error.value = errorMessage(err);
  }
}

load();
const timer = setInterval(load, 30_000);
onBeforeUnmount(() => clearInterval(timer));

async function backupNow() {
  isBackingUp.value = true;
  backupError.value = '';
  backupNotice.value = '';
  try {
    const res = await sendJson<{ arquivo: string }>('POST', '/api/servidor/backup');
    backupNotice.value = `Backup criado: ${res.arquivo}`;
    await load();
  } catch (err) {
    backupError.value = errorMessage(err);
  } finally {
    isBackingUp.value = false;
  }
}

const formatDate = (iso: string) => {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString('pt-BR');
};
const formatSize = (bytes: number) =>
  bytes >= 1 << 30 ? `${(bytes / (1 << 30)).toFixed(1)} GB` : `${(bytes / (1 << 20)).toFixed(1)} MB`;
const fileName = (path: string) => path.split('/').pop() ?? path;
const dockerType: Record<string, string> = {
  Images: 'Imagens',
  Containers: 'Containers',
  'Local Volumes': 'Volumes',
  'Build Cache': 'Cache de build',
};
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Servidor</h1>
      <p class="muted">Estado do laboratório. Atualiza a cada 30 segundos.</p>
    </div>
  </div>
  <p v-if="error" class="error" role="alert">{{ error }}</p>
  <template v-if="status">
    <div class="grid gap-6 md:grid-cols-2">
      <Box title="Versão e fila">
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 m-0">
          <dt class="muted">Versão</dt>
          <dd class="m-0">{{ status.versao }} <span class="muted">({{ status.commit }})</span></dd>
          <dt class="muted">Compilada em</dt>
          <dd class="m-0">{{ formatDate(status.compilado_em) }}</dd>
          <dt class="muted">No ar desde</dt>
          <dd class="m-0">{{ formatDate(status.iniciado_em) }}</dd>
          <dt class="muted">Raiz</dt>
          <dd class="m-0"><code>{{ status.raiz }}</code></dd>
          <dt class="muted">Teste em andamento</dt>
          <dd class="m-0">
            <RouterLink v-if="status.executando" :to="`/execucoes/${status.executando}`">{{ status.executando }}</RouterLink>
            <span v-else>nenhum</span>
          </dd>
          <dt class="muted">Na fila</dt>
          <dd class="m-0">{{ status.na_fila }}</dd>
          <dt class="muted">Atualização</dt>
          <dd class="m-0">{{ status.drenando ? 'drenando a fila para atualizar' : 'nenhuma em andamento' }}</dd>
        </dl>
      </Box>
      <Box title="Pendências">
        <ul class="m-0">
          <li>
            <RouterLink to="/usuarios">{{ status.usuarios_pendentes }} pedido(s) de acesso</RouterLink> aguardando liberação
          </li>
          <li>
            <RouterLink to="/relatos">{{ status.relatos.aguardando }} relato(s)</RouterLink> aguardando envio,
            <span :class="{ 'text-critical-text': status.relatos.com_erro }">{{ status.relatos.com_erro }} com falha</span>
          </li>
          <li>
            GitHub:
            <template v-if="status.github?.origem">
              {{ status.github.origem === 'painel' ? `@${status.github.login_github}` : 'token do servidor' }}
              em <code>{{ status.github.repositorio }}</code>
              <span v-if="status.github.erro" class="text-critical-text"> ({{ status.github.erro }})</span>
            </template>
            <span v-else><span class="text-warn-text">não conectado</span><template v-if="currentUser?.mantenedor">
              · <RouterLink to="/relatos">conectar em Relatos</RouterLink></template></span>
          </li>
        </ul>
      </Box>
    </div>
    <Box title="Backups" class="mt-6">
      <template #actions>
        <button class="btn small" type="button" :disabled="isBackingUp" @click="backupNow">
          {{ isBackingUp ? 'Fazendo backup…' : 'Fazer backup agora' }}
        </button>
      </template>
      <p v-if="backupError" class="error" role="alert">{{ backupError }}</p>
      <p v-if="backupNotice" class="info-box" role="status">{{ backupNotice }}</p>
      <p class="small">
        Automático a cada {{ status.backup.config.intervalo }}; mantém {{ status.backup.config.horarios }} horários,
        {{ status.backup.config.diarios }} diários e {{ status.backup.config.semanais }} semanais
        em <code>{{ status.backup.config.destino || 'dados/backups' }}</code>. Para restaurar, use
        <code>lab-carga restaurar &lt;arquivo&gt;</code> no servidor: a restauração troca o banco em uso.
      </p>
      <div class="overflow-x-auto">
        <table>
          <thead>
            <tr>
              <th>Quando</th>
              <th>Motivo</th>
              <th>Arquivo</th>
              <th class="num">Tamanho</th>
              <th>Resultado</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="b in status.backup.copias" :key="b.arquivo + b.feito_em">
              <td>{{ formatDate(b.feito_em) }}</td>
              <td>{{ b.motivo }}</td>
              <td><code :title="b.arquivo">{{ fileName(b.arquivo) }}</code></td>
              <td class="num">{{ formatSize(b.tamanho) }}</td>
              <td :class="b.ok ? 'text-good-text' : 'text-critical-text'" :title="b.erro">{{ b.ok ? 'ok' : 'falhou' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-if="!status.backup.copias.length">Nenhum backup registrado ainda.</p>
    </Box>
    <Box title="Uso de disco do Docker" class="mt-6">
      <div v-if="status.docker.length" class="overflow-x-auto">
        <table>
          <thead>
            <tr>
              <th>Tipo</th>
              <th class="num">Total</th>
              <th class="num">Em uso</th>
              <th class="num">Tamanho</th>
              <th class="num">Recuperável</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="d in status.docker" :key="d.tipo">
              <td>{{ dockerType[d.tipo] ?? d.tipo }}</td>
              <td class="num">{{ d.total }}</td>
              <td class="num">{{ d.ativos }}</td>
              <td class="num">{{ d.tamanho }}</td>
              <td class="num">{{ d.recuperavel }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="warning">O Docker não respondeu. Confira se o serviço está ativo nesta máquina; sem ele, nenhum
        teste roda.</p>
    </Box>
  </template>
  <UpdateBox v-if="currentUser?.mantenedor" class="mt-6" />
  <StateMigrationBox v-if="isAdmin" class="mt-6" />
  <div v-if="isAdmin" class="mt-6">
    <DiagnosticsBox />
  </div>
</template>
