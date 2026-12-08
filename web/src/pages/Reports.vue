<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref } from 'vue';
import Box from '../components/Box.vue';
import { errorMessage, fetchJson, sendForm, sendJson } from '../api';
import { currentUser } from '../auth';

interface Option {
  id: string;
  nome: string;
  label: string;
}

interface Options {
  tipos: Option[];
  etiquetas: Option[];
  github_configurado: boolean;
  max_anexos: number;
  max_anexo_mb: number;
}

interface Report {
  id: number;
  autor: string;
  tipo: string;
  titulo: string;
  descricao: string;
  etiquetas: string[];
  anexos: string[];
  issue_numero: number;
  issue_url: string;
  erro: string;
  criado_em: string;
  enviado_em: string;
}

const options = ref<Options | null>(null);
const reports = ref<Report[]>([]);
const error = ref('');
const connectError = ref('');
const connectNotice = ref('');
const attachmentError = ref('');
const submitError = ref('');
const submitNotice = ref('');
const listError = ref('');
const listNotice = ref('');
const isBusy = ref(false);
const isMaintainer = computed(() => currentUser.value?.mantenedor === true);

interface Connection {
  origem: '' | 'painel' | 'ambiente';
  repositorio: string;
  client_id: string;
  login_github: string;
  conectado_por: string;
  expira_em: string;
  renovacao_expira_em: string;
  erro: string;
}

interface DeviceCode {
  codigo: string;
  endereco: string;
  intervalo: number;
  expira_em_segundos: number;
}

const connection = ref<Connection | null>(null);
const connectForm = reactive({ client_id: '', repositorio: '' });
const device = ref<DeviceCode | null>(null);
let pollTimer: ReturnType<typeof setTimeout> | undefined;

async function loadConnection() {
  if (!isMaintainer.value) return;
  connection.value = await fetchJson<Connection>('/api/github');
  connectForm.client_id ||= connection.value.client_id;
  connectForm.repositorio ||= connection.value.repositorio;
}

async function startConnect() {
  connectError.value = '';
  connectNotice.value = '';
  try {
    device.value = await sendJson<DeviceCode>('POST', '/api/github/conectar', connectForm);
    schedulePoll(device.value.intervalo);
  } catch (err) {
    connectError.value = errorMessage(err);
  }
}

function schedulePoll(seconds: number) {
  clearTimeout(pollTimer);
  pollTimer = setTimeout(pollConnect, Math.max(seconds, 5) * 1000);
}

async function pollConnect() {
  try {
    const res = await sendJson<{ situacao: string }>('POST', '/api/github/conectar/verificar');
    if (res.situacao === 'pendente') {
      schedulePoll(device.value?.intervalo ?? 5);
      return;
    }
    device.value = null;
    connectNotice.value = 'GitHub conectado. O token é renovado automaticamente.';
    await Promise.all([loadConnection(), load()]);
  } catch (err) {
    device.value = null;
    connectError.value = errorMessage(err);
  }
}

async function disconnect() {
  if (!confirm('Desconectar o GitHub? Os relatos novos ficam guardados até uma nova conexão.')) return;
  connectError.value = '';
  connectNotice.value = '';
  try {
    await sendJson('DELETE', '/api/github');
    await loadConnection();
  } catch (err) {
    connectError.value = errorMessage(err);
  }
}

const formatDate = (iso: string) => (iso ? new Date(iso).toLocaleString('pt-BR') : '—');
const form = reactive({ tipo: 'problema', titulo: '', descricao: '', etiquetas: [] as string[] });
const images = ref<{ file: File; url: string }[]>([]);

const kindName = (id: string) => options.value?.tipos.find((k) => k.id === id)?.nome ?? id;
const tagName = (id: string) => options.value?.etiquetas.find((t) => t.id === id)?.nome ?? id;

async function load() {
  const [opts, list] = await Promise.all([
    fetchJson<Options>('/api/relatos/opcoes'),
    fetchJson<Report[]>('/api/relatos'),
  ]);
  options.value = opts;
  reports.value = list ?? [];
}

Promise.all([load(), loadConnection()]).catch((err) => {
  error.value = errorMessage(err);
});

function addImages(files: Iterable<File>) {
  attachmentError.value = '';
  const max = options.value?.max_anexos ?? 5;
  const maxBytes = (options.value?.max_anexo_mb ?? 5) << 20;
  for (const file of files) {
    if (!file.type.startsWith('image/')) continue;
    if (images.value.length >= max) {
      attachmentError.value = `Anexe no máximo ${max} imagens.`;
      return;
    }
    if (file.size > maxBytes) {
      attachmentError.value = `${file.name || 'A imagem'} passa de ${options.value?.max_anexo_mb ?? 5} MB.`;
      continue;
    }
    images.value.push({ file, url: URL.createObjectURL(file) });
  }
}

function onPick(event: Event) {
  const input = event.target as HTMLInputElement;
  addImages(input.files ?? []);
  input.value = '';
}

// Ctrl+V with a screenshot on the clipboard attaches it directly.
function onPaste(event: ClipboardEvent) {
  const files = Array.from(event.clipboardData?.files ?? []);
  if (files.length) {
    event.preventDefault();
    addImages(files);
  }
}

function removeImage(index: number) {
  attachmentError.value = '';
  const [removed] = images.value.splice(index, 1);
  if (removed) URL.revokeObjectURL(removed.url);
}

onBeforeUnmount(() => {
  images.value.forEach((i) => URL.revokeObjectURL(i.url));
  clearTimeout(pollTimer);
});

async function submit() {
  attachmentError.value = '';
  submitError.value = '';
  submitNotice.value = '';
  isBusy.value = true;
  try {
    const data = new FormData();
    data.append('tipo', form.tipo);
    data.append('titulo', form.titulo);
    data.append('descricao', form.descricao);
    form.etiquetas.forEach((t) => data.append('etiquetas', t));
    images.value.forEach((i) => data.append('anexos', i.file));
    await sendForm('/api/relatos', data);
    Object.assign(form, { titulo: '', descricao: '', etiquetas: [] });
    images.value.forEach((i) => URL.revokeObjectURL(i.url));
    images.value = [];
    submitNotice.value = options.value?.github_configurado
      ? 'Relato enviado. Ele vira uma issue no GitHub em instantes.'
      : 'Relato registrado. Ele vira uma issue quando a integração com o GitHub for configurada.';
    await load();
  } catch (err) {
    submitError.value = errorMessage(err);
  } finally {
    isBusy.value = false;
  }
}

async function retry(r: Report) {
  listError.value = '';
  listNotice.value = '';
  try {
    await sendJson('POST', `/api/relatos/${r.id}/reenviar`);
    listNotice.value = `Relato #${r.id} reenviado.`;
    await load();
  } catch (err) {
    listError.value = errorMessage(err);
  }
}
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Relatos</h1>
      <p class="muted">Conte um problema, proponha uma melhoria ou tire uma dúvida. Cada relato vira uma issue para os mantenedores.</p>
    </div>
  </div>
  <p v-if="error" class="error" role="alert">{{ error }}</p>
  <Box v-if="isMaintainer && connection" title="Integração com o GitHub">
    <p v-if="connectError" class="error" role="alert">{{ connectError }}</p>
    <p v-if="connectNotice" class="info-box" role="status">{{ connectNotice }}</p>
    <template v-if="connection.origem === 'painel'">
      <p>
        Conectado como <strong>@{{ connection.login_github }}</strong> em <code>{{ connection.repositorio }}</code>
        <span v-if="connection.conectado_por"> (por {{ connection.conectado_por }})</span>.
        As issues são abertas em nome dessa conta.
      </p>
      <p class="small">
        Token atual até {{ formatDate(connection.expira_em) }}, renovado automaticamente.
        Sem o painel no ar, a renovação vale até {{ formatDate(connection.renovacao_expira_em) }}.
      </p>
      <p v-if="connection.erro" class="error" role="alert">{{ connection.erro }}</p>
    </template>
    <p v-else-if="connection.origem === 'ambiente'">
      Usando o token do servidor (<code>LAB_GITHUB_TOKEN</code>) em <code>{{ connection.repositorio }}</code>.
      Conecte sua conta abaixo para usar um token renovado automaticamente.
    </p>
    <p v-else class="info-box">
      Nenhuma conexão: os relatos ficam guardados e são enviados assim que o GitHub for conectado.
    </p>
    <div v-if="device" class="info-box" role="status">
      Abra <a :href="device.endereco" target="_blank" rel="noopener">{{ device.endereco }}</a> e digite o código
      <strong class="font-mono tracking-[.08em] text-[18px]">{{ device.codigo }}</strong>. Esta página detecta a autorização sozinha.
    </div>
    <form v-else class="fields" @submit.prevent="startConnect">
      <div class="field-row">
        <div class="field">
          <label class="title" for="client_id">Client ID do GitHub App</label>
          <input id="client_id" v-model="connectForm.client_id" placeholder="Iv23li…" required>
        </div>
        <div class="field">
          <label class="title" for="repositorio">Repositório</label>
          <input id="repositorio" v-model="connectForm.repositorio" placeholder="dono/nome" required>
        </div>
      </div>
      <div>
        <button class="btn">{{ connection.origem === 'painel' ? 'Reconectar' : 'Conectar ao GitHub' }}</button>
        <button
          v-if="connection.origem === 'painel'"
          class="btn secondary ml-2"
          type="button"
          @click="disconnect"
        >Desconectar</button>
      </div>
      <details class="small">
        <summary>Como criar o GitHub App (uma vez)</summary>
        <ol>
          <li>GitHub → Settings → Developer settings → GitHub Apps → New GitHub App.</li>
          <li>Homepage URL: qualquer endereço (ex.: o do repositório). Desmarque Webhook → Active.</li>
          <li>Marque <strong>Enable Device Flow</strong>; mantenha a expiração de tokens ativada.</li>
          <li>Permissões do repositório: <strong>Issues</strong> e <strong>Contents</strong> em Read and write.</li>
          <li>Crie, copie o <strong>Client ID</strong> e, em Install App, instale só no repositório do lab-carga.</li>
        </ol>
      </details>
    </form>
  </Box>
  <Box v-if="options" title="Novo relato" :class="{ 'mt-6': isMaintainer && connection }">
    <form class="fields" @submit.prevent="submit" @paste="onPaste">
      <fieldset class="field">
        <legend class="title">Tipo</legend>
        <div class="chips">
          <label v-for="k in options.tipos" :key="k.id">
            <input v-model="form.tipo" type="radio" name="tipo" :value="k.id"> {{ k.nome }}
          </label>
        </div>
      </fieldset>
      <div class="field">
        <label class="title" for="titulo">Título</label>
        <input id="titulo" v-model="form.titulo" maxlength="120" required>
      </div>
      <div class="field">
        <label class="title" for="descricao">Descrição</label>
        <textarea
          id="descricao"
          v-model="form.descricao"
          rows="7"
          required
          :placeholder="form.tipo === 'problema'
            ? 'O que aconteceu, o que você esperava e como reproduzir.'
            : 'Qual problema isso resolve e como você imagina a solução.'"
        ></textarea>
      </div>
      <fieldset class="field">
        <legend class="title">Áreas</legend>
        <div class="chips">
          <label v-for="t in options.etiquetas" :key="t.id">
            <input v-model="form.etiquetas" type="checkbox" :value="t.id"> {{ t.nome }}
          </label>
        </div>
      </fieldset>
      <div class="field relative">
        <div class="title text-[13px] font-medium mb-1.5">Prints e fotos</div>
        <input
          id="anexos"
          class="peer absolute !w-px h-px opacity-0"
          type="file"
          accept="image/png,image/jpeg,image/gif,image/webp"
          multiple
          @change="onPick"
        >
        <label
          for="anexos"
          class="btn secondary small peer-focus-visible:outline-2 peer-focus-visible:outline-accent peer-focus-visible:outline-offset-2"
        >Escolher imagens</label>
        <p v-if="attachmentError" class="text-critical-text text-[13px] my-1" role="alert">{{ attachmentError }}</p>
        <p class="small">Até {{ options.max_anexos }} imagens de {{ options.max_anexo_mb }} MB. Você também pode colar um print com Ctrl+V.</p>
        <div v-if="images.length" class="flex flex-wrap gap-3 mt-2">
          <figure v-for="(img, i) in images" :key="img.url" class="m-0 grid gap-1 justify-items-start">
            <img :src="img.url" :alt="img.file.name" class="h-24 rounded border border-border object-cover">
            <button class="btn small secondary" type="button" @click="removeImage(i)">Remover</button>
          </figure>
        </div>
      </div>
      <p v-if="submitError" class="error" role="alert">{{ submitError }}</p>
      <p v-if="submitNotice" class="info-box" role="status">{{ submitNotice }}</p>
      <button class="btn" :disabled="isBusy">{{ isBusy ? 'Enviando…' : 'Enviar relato' }}</button>
    </form>
  </Box>
  <Box :title="isMaintainer ? 'Todos os relatos' : 'Meus relatos'" class="mt-6">
    <p v-if="listError" class="error" role="alert">{{ listError }}</p>
    <p v-if="listNotice" class="info-box" role="status">{{ listNotice }}</p>
    <div class="overflow-x-auto">
      <table>
        <thead>
          <tr>
            <th>#</th>
            <th>Título</th>
            <th>Tipo</th>
            <th>Áreas</th>
            <th v-if="isMaintainer">Autor</th>
            <th>Anexos</th>
            <th>Situação</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in reports" :key="r.id">
            <td>{{ r.id }}</td>
            <td>{{ r.titulo }}</td>
            <td>{{ kindName(r.tipo) }}</td>
            <td>{{ r.etiquetas.map(tagName).join(', ') || '—' }}</td>
            <td v-if="isMaintainer">{{ r.autor }}</td>
            <td>
              <a
                v-for="a in r.anexos"
                :key="a"
                :href="`/api/relatos/${r.id}/anexos/${a}`"
                target="_blank"
                rel="noopener"
                class="mr-2"
              >{{ a }}</a>
              <span v-if="!r.anexos.length">—</span>
            </td>
            <td>
              <a v-if="r.issue_url" :href="r.issue_url" target="_blank" rel="noopener">Issue #{{ r.issue_numero }}</a>
              <template v-else-if="r.erro">
                <span class="text-critical-text" :title="r.erro">Falha ao enviar</span>
                <button v-if="isMaintainer" class="btn small secondary ml-2" type="button" @click="retry(r)">Reenviar</button>
              </template>
              <span v-else>Aguardando envio</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="!reports.length">Nenhum relato ainda.</p>
  </Box>
</template>
