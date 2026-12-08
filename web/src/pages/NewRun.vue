<script setup lang="ts">
import { computed, ref, useTemplateRef } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { ApiError, errorMessage, fetchJson, notifySessionExpired } from '../api';
import RepoLinkForm from '../components/RepoLinkForm.vue';
import { formatMb } from '../format';
import type { NewRunPage } from '../types';

const route = useRoute();
const router = useRouter();

const database = ref('');
const projectName = ref(typeof route.query.projeto === 'string' ? route.query.projeto : '');
// The ZIP form starts open when the dev came for it (link "Prefere enviar um .zip?" or a ZIP run to resend).
const zipOpen = ref(Boolean(route.query.zip || route.query.projeto));
const maxMb = ref<number | null>(null);
const error = ref('');
const zipError = ref('');
// `analysing`: every byte was sent and the server is still inspecting the project.
// It is also where the page stays, locked, after a successful upload until navigation.
type Phase = { kind: 'idle' } | { kind: 'uploading'; progress: number } | { kind: 'analysing' };

const phase = ref<Phase>({ kind: 'idle' });
const isUploading = computed(() => phase.value.kind !== 'idle');
const uploadProgress = computed(() =>
  phase.value.kind === 'uploading' ? phase.value.progress : phase.value.kind === 'analysing' ? 100 : 0,
);
const draggingApp = ref(false);
const draggingScenarios = ref(false);
const appInput = useTemplateRef<HTMLInputElement>('appFileInput');
const scenariosInput = useTemplateRef<HTMLInputElement>('scenariosFileInput');
const zipFile = ref<File | null>(null);
const scenariosFile = ref<File | null>(null);

const sizeError = computed(() => {
  if (!zipFile.value || maxMb.value === null || zipFile.value.size <= maxMb.value * 2 ** 20) return '';
  return `O arquivo tem ${formatMb(zipFile.value.size)} e ultrapassa o limite de ${maxMb.value} MB.`;
});

const uploadStatusText = computed(() =>
  phase.value.kind === 'analysing' ? 'Analisando o projeto…' : `Enviando… ${uploadProgress.value}%`,
);
const submitLabel = computed(() => (isUploading.value ? uploadStatusText.value : 'Enviar e continuar'));
const fileButtonLabel = (file: File | null) => (file ? 'Trocar arquivo' : 'Selecionar arquivo');
const fileDescription = (file: File | null) =>
  file ? `${file.name} · ${formatMb(file.size)}` : 'Nenhum arquivo selecionado';

function selectFile(which: 'app' | 'scenarios') {
  if (which === 'app') zipFile.value = appInput.value?.files?.[0] ?? null;
  else scenariosFile.value = scenariosInput.value?.files?.[0] ?? null;
  zipError.value = '';
}

function handleDrop(
  event: DragEvent,
  inputEl: HTMLInputElement | null,
  which: 'app' | 'scenarios',
) {
  if (which === 'app') draggingApp.value = false;
  else draggingScenarios.value = false;
  const file = event.dataTransfer?.files[0];
  if (!inputEl || !file) return;
  const transfer = new DataTransfer();
  transfer.items.add(file);
  inputEl.files = transfer.files;
  selectFile(which);
}

function uploadWithProgress(formData: FormData): Promise<{ id: string }> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', '/api/envios');
    xhr.upload.addEventListener('progress', (event) => {
      if (event.lengthComputable && phase.value.kind === 'uploading') {
        phase.value = { kind: 'uploading', progress: Math.min(100, Math.round((event.loaded / event.total) * 100)) };
      }
    });
    xhr.upload.addEventListener('load', () => {
      if (phase.value.kind === 'uploading') phase.value = { kind: 'analysing' };
    });
    xhr.addEventListener('load', () => {
      if (xhr.status === 401) notifySessionExpired();
      if (xhr.status === 204) {
        resolve(undefined as unknown as { id: string });
        return;
      }
      const contentType = xhr.getResponseHeader('Content-Type') ?? '';
      let body: unknown = xhr.responseText;
      if (contentType.includes('application/json')) {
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
        resolve(body as { id: string });
      }
    });
    xhr.addEventListener('error', () =>
      reject(new Error('Falha de conexão ao enviar os arquivos.')),
    );
    xhr.addEventListener('abort', () => reject(new Error('Envio cancelado.')));
    xhr.send(formData);
  });
}

fetchJson<NewRunPage>('/api/novo').then(
  (d) => {
    maxMb.value = d.limite_mb;
  },
  (err) => (error.value = errorMessage(err)),
);

async function submit() {
  if (sizeError.value) {
    zipError.value = sizeError.value;
    return;
  }
  zipError.value = '';
  const data = new FormData();
  data.append('banco', database.value);
  data.append('projeto', projectName.value);
  if (zipFile.value) data.append('app', zipFile.value);
  if (scenariosFile.value) data.append('cenarios', scenariosFile.value);
  phase.value = { kind: 'uploading', progress: 0 };
  try {
    const { id } = await uploadWithProgress(data);
    await router.push(`/envios/${id}/configurar`);
  } catch (err) {
    zipError.value = errorMessage(err);
    phase.value = { kind: 'idle' };
  }
}
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Novo teste de carga</h1>
    </div>
  </div>
  <div v-if="error" class="error" role="alert">{{ error }}</div>

  <RepoLinkForm class="max-w-[760px] mb-6" />

  <details class="max-w-[760px]" :open="zipOpen" @toggle="zipOpen = ($event.target as HTMLDetailsElement).open">
    <summary class="cursor-pointer">Enviar um .zip (teste avulso)</summary>
    <p class="muted small">Para código ainda não commitado ou repositório que o servidor não acessa.
      Cada nova versão precisa de um novo envio.</p>
    <ol class="steps">
      <li class="current">1. Enviar o projeto</li>
      <li>2. Configurar o teste</li>
      <li>3. Resultado</li>
    </ol>
    <form class="fields" @submit.prevent="submit">
      <fieldset :disabled="isUploading">
        <legend>Banco de dados</legend>
        <div class="db-choice field">
          <label class="option">
            <input v-model="database" type="radio" name="banco" value="mysql" required>
            <div>
              <b>MySQL</b>
              <span>MySQL 8.4 (também serve para MariaDB)</span>
            </div>
          </label>
          <label class="option">
            <input v-model="database" type="radio" name="banco" value="pgsql" required>
            <div>
              <b>PostgreSQL</b>
              <span>PostgreSQL 17</span>
            </div>
          </label>
        </div>
      </fieldset>

      <fieldset :disabled="isUploading">
        <legend>Identificação</legend>
        <div class="field-row">
          <div class="field">
            <label class="title" for="projeto">Nome do projeto</label>
            <input
              id="projeto"
              v-model="projectName"
              type="text"
              name="projeto"
              required
              maxlength="80"
              placeholder="ex.: Castração Animal"
            >
          </div>
        </div>
      </fieldset>

      <fieldset :disabled="isUploading">
        <legend>Arquivos do teste</legend>
        <div
          class="field file-drop"
          :class="{ dragging: draggingApp, selected: zipFile }"
          @dragover.prevent="draggingApp = true"
          @dragleave="draggingApp = false"
          @drop.prevent="handleDrop($event, appInput, 'app')"
        >
          <label class="title" for="app-file">Código da aplicação (.zip)</label>
          <input
            id="app-file"
            ref="appFileInput"
            class="peer absolute !w-px h-px opacity-0"
            type="file"
            name="app"
            accept=".zip,application/zip"
            required
            :disabled="isUploading"
            @change="selectFile('app')"
          >
          <label
            for="app-file"
            class="btn secondary peer-focus-visible:outline-2 peer-focus-visible:outline-accent peer-focus-visible:outline-offset-2 peer-disabled:opacity-60 peer-disabled:cursor-not-allowed"
          >{{ fileButtonLabel(zipFile) }}</label>
          <div class="help" aria-live="polite">{{ fileDescription(zipFile) }}</div>
          <div class="help">Arraste ou selecione o arquivo. Inclua <code>composer.lock</code>;
            <code>vendor/</code> e <code>node_modules/</code> são dispensáveis e <code>.env</code> é ignorado.
            Limite: {{ maxMb ?? '…' }} MB.</div>
        </div>
        <div
          class="field file-drop"
          :class="{ dragging: draggingScenarios, selected: scenariosFile }"
          @dragover.prevent="draggingScenarios = true"
          @dragleave="draggingScenarios = false"
          @drop.prevent="handleDrop($event, scenariosInput, 'scenarios')"
        >
          <label class="title" for="scenarios-file">Cenários k6 (.js ou .zip)
            <span class="muted font-normal">— opcional</span>
          </label>
          <input
            id="scenarios-file"
            ref="scenariosFileInput"
            class="peer absolute !w-px h-px opacity-0"
            type="file"
            name="cenarios"
            accept=".js,.zip"
            :disabled="isUploading"
            @change="selectFile('scenarios')"
          >
          <label
            for="scenarios-file"
            class="btn secondary peer-focus-visible:outline-2 peer-focus-visible:outline-accent peer-focus-visible:outline-offset-2 peer-disabled:opacity-60 peer-disabled:cursor-not-allowed"
          >{{ fileButtonLabel(scenariosFile) }}</label>
          <div class="help" aria-live="polite">{{ fileDescription(scenariosFile) }}</div>
          <div class="help">Só se os cenários não estiverem em <code>lab-carga/</code> no zip.
            <a href="/modelo.zip">Baixe o modelo</a> ou veja
            <RouterLink to="/ajuda">como escrever cenários</RouterLink>.</div>
        </div>
      </fieldset>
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
      <p v-if="isUploading" class="small" aria-live="polite">{{ uploadStatusText }}</p>
      <p v-if="sizeError || zipError" class="error" role="alert">{{ sizeError || zipError }}</p>
      <button type="submit" class="btn large" :disabled="isUploading || !!sizeError">{{ submitLabel }}</button>
    </form>
  </details>
</template>
