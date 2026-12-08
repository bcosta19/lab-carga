<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue';
import Box from './Box.vue';
import { ApiError, errorMessage, fetchJson, notifySessionExpired, sendJson } from '../api';

interface Manifest {
  formato: number;
  versao: string;
  commit: string;
  versao_esquema: number;
  criado_em: string;
  origem: string;
  incluir_testes: boolean;
  partes: string[];
  tamanhos: Record<string, number>;
}

interface PendingImport {
  diretorio: string;
  manifesto: Manifest;
  usuarios: number;
  projetos: number;
  execucoes: number;
  preparado_em: string;
  confirmado: boolean;
}

interface ImportOutcome {
  ok: boolean;
  erro?: string;
  aplicado_em: string;
  importacao?: PendingImport;
  backup_seguranca?: string;
  anterior?: string;
}

interface StateStatus {
  tamanhos: Record<string, number>;
  pendente: PendingImport | null;
  ultima: ImportOutcome | null;
  executando: boolean;
  na_fila: number;
}

const parts: { key: string; label: string; tests?: boolean }[] = [
  { key: 'banco', label: 'Banco: usuários, projetos, histórico, relatórios e integrações' },
  { key: 'projetos', label: 'Repositórios dos projetos' },
  { key: 'relatos', label: 'Anexos dos relatos' },
  { key: 'artefatos', label: 'Artefatos' },
  { key: 'envios', label: 'Envios: código das versões testadas', tests: true },
  { key: 'execucoes', label: 'Resultados dos testes: logs, métricas e arquivos', tests: true },
];

const status = ref<StateStatus | null>(null);
const error = ref('');
const notice = ref('');
const includeTests = ref(true);
const file = ref<File | null>(null);
const fileInput = ref<HTMLInputElement | null>(null);
// `verifying`: every byte was sent and the server is still checking the archive.
// `busy`: an apply/cancel request is in flight.
type Phase =
  | { kind: 'idle' }
  | { kind: 'uploading'; progress: number }
  | { kind: 'verifying' }
  | { kind: 'busy' }
  | { kind: 'restarting' };

const phase = ref<Phase>({ kind: 'idle' });
const isIdle = computed(() => phase.value.kind === 'idle');
const isUploading = computed(() => phase.value.kind === 'uploading' || phase.value.kind === 'verifying');
const isRestarting = computed(() => phase.value.kind === 'restarting');
const uploadProgress = computed(() =>
  phase.value.kind === 'uploading' ? phase.value.progress : phase.value.kind === 'verifying' ? 100 : 0,
);
let pollTimer: ReturnType<typeof setTimeout> | undefined;
let uploadRequest: XMLHttpRequest | null = null;

async function load() {
  try {
    status.value = await fetchJson<StateStatus>('/api/servidor/estado');
    error.value = '';
  } catch (err) {
    error.value = errorMessage(err);
  }
}

load();
onBeforeUnmount(() => {
  clearTimeout(pollTimer);
  uploadRequest?.abort();
});

const formatDate = (iso: string) => {
  const d = new Date(iso);
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString('pt-BR');
};
const formatSize = (bytes: number) =>
  bytes >= 1 << 30 ? `${(bytes / (1 << 30)).toFixed(1)} GB` : `${(bytes / (1 << 20)).toFixed(1)} MB`;
const size = (key: string) => status.value?.tamanhos[key] ?? 0;
const testsSize = computed(() => size('envios') + size('execucoes'));
const exportSize = computed(() =>
  parts.reduce((total, p) => total + (p.tests && !includeTests.value ? 0 : size(p.key)), 0),
);
const exportUrl = computed(() => `/api/servidor/estado/exportar?incluir_testes=${includeTests.value ? 1 : 0}`);
const queueBusy = computed(() => !!status.value && (status.value.executando || status.value.na_fila > 0));

function selectFile(event: Event) {
  file.value = (event.target as HTMLInputElement).files?.[0] ?? null;
}

function upload(data: File): Promise<PendingImport> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    uploadRequest = xhr;
    xhr.open('POST', '/api/servidor/estado/importar');
    xhr.setRequestHeader('Content-Type', 'application/gzip');
    xhr.upload.addEventListener('progress', (event) => {
      if (event.lengthComputable && phase.value.kind === 'uploading') {
        phase.value = { kind: 'uploading', progress: Math.min(100, Math.round((event.loaded / event.total) * 100)) };
      }
    });
    xhr.upload.addEventListener('load', () => {
      if (phase.value.kind === 'uploading') phase.value = { kind: 'verifying' };
    });
    xhr.addEventListener('load', () => {
      if (xhr.status === 401) notifySessionExpired();
      let body: unknown = xhr.responseText;
      if ((xhr.getResponseHeader('Content-Type') ?? '').includes('application/json')) {
        try {
          body = JSON.parse(xhr.responseText) as unknown;
        } catch {
          reject(new Error('Resposta inválida do servidor.'));
          return;
        }
      }
      if (xhr.status < 200 || xhr.status >= 300) {
        const msg =
          typeof body === 'object' && body !== null && 'erro' in body
            ? String((body as { erro: unknown }).erro)
            : String(body || xhr.statusText);
        reject(new ApiError(msg, xhr.status));
      } else {
        resolve(body as PendingImport);
      }
    });
    xhr.addEventListener('error', () => reject(new Error('Falha de conexão ao enviar o arquivo.')));
    xhr.addEventListener('abort', () => reject(new Error('Envio cancelado.')));
    xhr.send(data);
  });
}

async function sendFile() {
  if (!file.value || !isIdle.value) return;
  phase.value = { kind: 'uploading', progress: 0 };
  error.value = '';
  notice.value = '';
  try {
    await upload(file.value);
    file.value = null;
    if (fileInput.value) fileInput.value.value = '';
    await load();
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    phase.value = { kind: 'idle' };
    uploadRequest = null;
  }
}

async function cancelImport() {
  if (!isIdle.value) return;
  phase.value = { kind: 'busy' };
  try {
    await sendJson('DELETE', '/api/servidor/estado/importar');
    notice.value = 'Importação descartada; os dados desta máquina não mudaram.';
    await load();
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    phase.value = { kind: 'idle' };
  }
}

async function applyImport() {
  if (!isIdle.value) return;
  const ok = window.confirm(
    'Substituir todos os dados desta máquina pelos importados e reiniciar o painel? ' +
      'Os usuários desta máquina deixam de existir; entre depois com um usuário da máquina de origem.',
  );
  if (!ok) return;
  phase.value = { kind: 'busy' };
  error.value = '';
  try {
    const res = await sendJson<{ mensagem: string }>('POST', '/api/servidor/estado/aplicar');
    notice.value = res.mensagem;
    phase.value = { kind: 'restarting' };
    waitForRestart(false);
  } catch (err) {
    error.value = errorMessage(err);
    await load();
    phase.value = { kind: 'idle' };
  }
}

// Sessions are invalidated by import. Detect that even when restart is faster
// than the polling interval and the page never observes a failed health request.
function waitForRestart(wentDown: boolean) {
  pollTimer = setTimeout(async () => {
    let up = false;
    try {
      up = (await fetch('/api/saude', { cache: 'no-store' })).ok;
      if (up) {
        const session = await fetch('/api/servidor/estado', { cache: 'no-store' });
        if (session.status === 401) {
          window.location.assign('/entrar?volta=/servidor');
          return;
        }
      }
    } catch {
      up = false;
    }
    if (up && wentDown) {
      window.location.assign('/servidor');
      return;
    }
    waitForRestart(wentDown || !up);
  }, 2000);
}
</script>

<template>
  <Box title="Migrar para outra máquina">
    <p class="small mt-0">
      Leva o laboratório inteiro para outra máquina: usuários, projetos, histórico dos testes, relatórios e
      integrações. São três passos:
    </p>
    <ol class="small">
      <li><strong>Aqui:</strong> exporte o estado e guarde o arquivo <code>.tar.gz</code>.</li>
      <li>
        <strong>Na máquina nova:</strong> instale o lab-carga (veja <code>docs/deploy.md</code>) e crie o
        administrador inicial pelo link de primeiro acesso.
      </li>
      <li>
        <strong>Lá:</strong> entre com esse administrador, abra esta página, importe o arquivo e aplique. O painel
        reinicia com os dados daqui.
      </li>
    </ol>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="notice" class="info-box" role="status">{{ notice }}</p>
    <p v-if="isRestarting" class="small" aria-live="polite">
      Reiniciando o painel… a página abre de novo quando ele voltar. Se não voltar em alguns minutos, inicie o
      lab-carga de novo nesta máquina: a importação é aplicada na partida.
    </p>
    <template v-if="status && !isRestarting">
      <h3>Exportar</h3>
      <div class="overflow-x-auto">
        <table>
          <thead>
            <tr>
              <th>Parte</th>
              <th class="num">Tamanho</th>
              <th>No arquivo</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in parts" :key="p.key">
              <td>{{ p.label }}</td>
              <td class="num">{{ formatSize(size(p.key)) }}</td>
              <td>{{ p.tests && !includeTests ? 'não' : 'sim' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p class="small muted">
        Ficam de fora os backups, o <code>lab.json</code>, a chave SSH de implantação (<code>dados/home/.ssh</code>)
        e os arquivos temporários: configure-os de novo na máquina nova.
      </p>
      <label class="flex items-center gap-2 small">
        <input v-model="includeTests" type="checkbox">
        Incluir resultados e envios dos testes ({{ formatSize(testsSize) }})
      </label>
      <p class="small muted">
        Sem eles, o histórico e as comparações continuam no banco, mas os logs e arquivos dos testes antigos não
        acompanham. Os repositórios serão preparados novamente no próximo teste; para repetir um ZIP antigo,
        envie-o outra vez. Envios omitidos não são reaproveitados.
      </p>
      <p class="flex items-center gap-3 flex-wrap">
        <a class="btn" :href="queueBusy ? undefined : exportUrl" :aria-disabled="queueBusy" download>
          Exportar estado (cerca de {{ formatSize(exportSize) }})
        </a>
        <span class="small muted">O arquivo é gerado enquanto baixa; mantenha a página aberta até terminar.</span>
      </p>
      <p v-if="queueBusy" class="warning">Espere os testes e a fila terminarem antes de exportar um estado consistente.</p>

      <h3>Importar de outra máquina</h3>
      <div class="warning">
        <p class="m-0">
          A importação <strong>substitui tudo nesta máquina</strong>: usuários e senhas, projetos, histórico e
          arquivos. Os usuários importados passam a valer aqui com as mesmas senhas, e quem só existe nesta máquina
          deixa de existir, inclusive o administrador criado na instalação. Antes da troca, o banco atual é copiado
          para <code>dados/backups</code> e os diretórios substituídos vão para
          <code>dados/importacao/anterior-&lt;data&gt;</code>; nada é apagado.
        </p>
        <p class="mb-0">
          A conexão com o GitHub e os segredos dos webhooks vêm junto no banco. As URLs dos webhooks apontam para o
          endereço da máquina antiga: atualize-as no GitHub ou GitLab de cada projeto.
        </p>
        <p class="mb-0">
          O pacote contém segredos: guarde-o como um backup confidencial. Depois da migração, reconecte o GitHub
          no destino antes de usar as duas máquinas ao mesmo tempo; elas não devem renovar o mesmo token.
        </p>
      </div>

      <div v-if="status.ultima" :class="status.ultima.ok ? 'info-box' : 'error'">
        <template v-if="status.ultima.ok">
          Última importação aplicada em {{ formatDate(status.ultima.aplicado_em) }}, vinda de
          <strong>{{ status.ultima.importacao?.manifesto.origem }}</strong>. Banco anterior em
          <code>{{ status.ultima.backup_seguranca || '—' }}</code>; dados anteriores em
          <code>{{ status.ultima.anterior }}</code>.
        </template>
        <template v-else>
          A última importação não foi aplicada ({{ formatDate(status.ultima.aplicado_em) }}):
          {{ status.ultima.erro }}. Os dados desta máquina não mudaram.
        </template>
      </div>

      <template v-if="status.pendente">
        <p class="small">Arquivo recebido e conferido, aguardando aplicação:</p>
        <dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 mt-0">
          <dt class="muted">Origem</dt>
          <dd class="m-0">{{ status.pendente.manifesto.origem || 'desconhecida' }}</dd>
          <dt class="muted">Exportado em</dt>
          <dd class="m-0">{{ formatDate(status.pendente.manifesto.criado_em) }}</dd>
          <dt class="muted">Versão de origem</dt>
          <dd class="m-0">
            {{ status.pendente.manifesto.versao }}
            <span class="muted">(esquema do banco {{ status.pendente.manifesto.versao_esquema }})</span>
          </dd>
          <dt class="muted">Conteúdo</dt>
          <dd class="m-0">
            {{ status.pendente.usuarios }} usuário(s), {{ status.pendente.projetos }} projeto(s),
            {{ status.pendente.execucoes }} teste(s)
          </dd>
          <dt class="muted">Resultados e envios</dt>
          <dd class="m-0">{{ status.pendente.manifesto.incluir_testes ? 'incluídos' : 'não incluídos' }}</dd>
          <dt class="muted">Recebido em</dt>
          <dd class="m-0">{{ formatDate(status.pendente.preparado_em) }}</dd>
        </dl>
        <p v-if="queueBusy" class="warning mt-4">
          Há teste em andamento ou na fila. A importação só pode ser aplicada com a fila vazia: espere terminar ou
          cancele os testes.
        </p>
        <p class="flex gap-2 flex-wrap mt-4">
          <button class="btn danger" type="button" :disabled="!isIdle || queueBusy" @click="applyImport">
            Aplicar e reiniciar
          </button>
          <button class="btn secondary" type="button" :disabled="!isIdle" @click="cancelImport">Cancelar</button>
        </p>
        <p class="small muted">
          O painel reinicia sozinho e passa a usar os dados importados; depois, entre com um usuário da máquina de
          origem.
        </p>
      </template>

      <form class="mt-4" @submit.prevent="sendFile">
        <label class="title block small" for="arquivo_estado">
          {{ status.pendente ? 'Enviar outro arquivo (substitui o recebido)' : 'Arquivo exportado pelo lab-carga' }}
        </label>
        <p class="flex items-center gap-2 flex-wrap">
          <input
            id="arquivo_estado"
            ref="fileInput"
            type="file"
            accept=".tar.gz,.tgz,application/gzip"
            :disabled="!isIdle"
            @change="selectFile"
          >
          <button class="btn secondary" type="submit" :disabled="!file || !isIdle">
            {{ phase.kind === 'verifying' ? 'Conferindo o arquivo…' : phase.kind === 'uploading' ? `Enviando… ${phase.progress}%` : 'Enviar arquivo' }}
          </button>
        </p>
        <div
          v-if="isUploading"
          class="progress"
          role="progressbar"
          :aria-valuenow="uploadProgress"
          aria-valuemin="0"
          aria-valuemax="100"
        >
          <b :style="{ width: uploadProgress + '%' }"></b>
        </div>
        <p class="small muted">
          Enviar só recebe e confere o arquivo; nada muda nesta máquina até você clicar em "Aplicar e reiniciar".
        </p>
      </form>
    </template>
  </Box>
</template>
