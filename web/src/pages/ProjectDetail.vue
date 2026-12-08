<script setup lang="ts">
import { computed, reactive, ref } from 'vue';
import { useRouter } from 'vue-router';
import { sendJson, errorMessage, fetchJson } from '../api';
import { currentUser } from '../auth';
import { useShortcuts } from '../shortcuts';
import { formatList, formatLevels, formatScenarios, calculateProgress, formatDate, formatRelative } from '../format';
import { now, useInterval } from '../clock';
import { setPageTitle } from '../title';
import type {
  RepoBranch,
  Upload,
  Run,
  ProjectForm,
  ProjectPage,
  RefCheck,
} from '../types';
import Box from '../components/Box.vue';
import ScenarioPrompt from '../components/ScenarioPrompt.vue';
import Badge from '../components/Badge.vue';
import RunStatus from '../components/RunStatus.vue';
import ProjectHistory from '../components/ProjectHistory.vue';

const props = defineProps<{ id: string }>();
const router = useRouter();
const baseUrl = `/api/projetos/${encodeURIComponent(props.id)}`;

const pageData = ref<ProjectPage | null>(null);
const error = ref('');
const setupError = ref('');
const memberError = ref('');
const settingsError = ref('');
const activeTab = ref<'project' | 'history'>('project');
const intervals = [0, 1, 5, 15, 60, 1440];

const form = reactive<ProjectForm>({
  nome: '',
  repo: '',
  branch_padrao: '',
  acompanhar: [],
  banco: '',
  intervalo_min: 0,
  rodar_ao_atualizar: false,
});
const trackedBranchesText = ref('');
const webhookCopied = ref(false);
let formPopulated = false;

let lastDefaultCommit = '';

async function reload() {
  const p = await fetchJson<ProjectPage>(baseUrl);
  pageData.value = p;
  setPageTitle(p.projeto.nome);
  // A new commit (or another default branch) changes what "Preparar o projeto" and the selected version show.
  const seen = `${p.projeto.branch_padrao}@${p.projeto.commit ?? ''}`;
  if (lastDefaultCommit && seen !== lastDefaultCommit && branches.value !== null) {
    void loadBranches().then(() => {
      if (selectedRef.value === p.projeto.branch_padrao) void verifyRef(selectedRef.value);
    });
  }
  lastDefaultCommit = seen;
  if (!formPopulated) {
    formPopulated = true;
    const pr = p.projeto;
    Object.assign(form, {
      nome: pr.nome,
      repo: pr.repo,
      branch_padrao: pr.branch_padrao,
      acompanhar: formatList(pr.acompanhar),
      banco: pr.banco,
      intervalo_min: intervals.includes(pr.intervalo_min) ? pr.intervalo_min : intervals[0]!,
      rodar_ao_atualizar: pr.rodar_ao_atualizar,
    } satisfies ProjectForm);
    trackedBranchesText.value = formatList(pr.acompanhar).join('\n');
  }
}

async function runAction(errorTarget: { value: string }, fn: () => Promise<unknown>) {
  try {
    await fn();
    errorTarget.value = '';
    await reload();
  } catch (err) {
    errorTarget.value = errorMessage(err);
  }
}

const isLive = computed(() => {
  const p = pageData.value;
  if (!p) return false;
  return (
    p.sincronizando ||
    !p.projeto.verificado_em ||
    formatList(p.execucoes).some((e) => e.ativa)
  );
});

// Also polls while the default branch waits for scenarios: their push starts the first test.
useInterval(
  () => 4000,
  () => (isLive.value || defaultBranchReady.value === false ? reload() : undefined),
);

const syncProject = () => runAction(error, () => sendJson('POST', `${baseUrl}/sincronizar`));
const clearSavedSetup = () => runAction(setupError, () => sendJson('DELETE', `${baseUrl}/montagem`));

function parseTrackedBranches() {
  const names = trackedBranchesText.value
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean);
  return [...new Set(names)];
}

const saveSettings = () =>
  runAction(settingsError, () => sendJson('PUT', baseUrl, { ...form, acompanhar: parseTrackedBranches() }));

async function deleteProject() {
  if (!confirm('Remover o projeto? O clone é apagado; os testes e relatórios ficam.')) return;
  settingsError.value = '';
  try {
    await sendJson('DELETE', baseUrl);
    await router.push('/projetos');
  } catch (err) {
    settingsError.value = errorMessage(err);
  }
}

async function copyWebhookUrl() {
  try {
    await navigator.clipboard.writeText(pageData.value?.gancho ?? '');
  } catch {
    const inputEl = document.querySelector<HTMLInputElement>('#webhook-url');
    inputEl?.focus();
    inputEl?.select();
    document.execCommand('copy');
  }
  webhookCopied.value = true;
  setTimeout(() => (webhookCopied.value = false), 3000);
}

const branches = ref<RepoBranch[] | null>(null);
const branchChoice = ref('');
const selectedRef = ref('');
const manualRef = ref('');
const refCheck = ref<RefCheck | null>(null);
const isCheckingRef = ref(false);
const isCreatingUpload = ref(false);
const refError = ref('');
let refRequestSeq = 0;

function neighborIndex(current: number, step: number, total: number) {
  if (current < 0) return step > 0 ? 0 : total - 1;
  return Math.max(0, Math.min(total - 1, current + step));
}

async function verifyRef(refName: string) {
  const chosen = refName.trim();
  if (!chosen) return;
  const reqId = ++refRequestSeq;
  selectedRef.value = chosen;
  refCheck.value = null;
  refError.value = '';
  isCheckingRef.value = true;
  try {
    const path = `${baseUrl}/verificar?ref=${encodeURIComponent(chosen)}`;
    const result = await fetchJson<RefCheck>(path);
    if (reqId !== refRequestSeq) return;
    refCheck.value = result;
    // The branch list shows the status of what was just verified.
    const b = branches.value?.find((x) => x.nome === chosen && x.commit === result.commit);
    if (b) Object.assign(b, { verificada: true, pronto: b.pronto || result.pronto });
  } catch (err) {
    if (reqId === refRequestSeq) refError.value = errorMessage(err);
  } finally {
    if (reqId === refRequestSeq) isCheckingRef.value = false;
  }
}

async function loadBranches() {
  try {
    branches.value = await fetchJson<RepoBranch[]>(`${baseUrl}/branches`);
    const defaultBranch = pageData.value?.projeto.branch_padrao;
    if (!selectedRef.value && defaultBranch && branches.value.some((b) => b.nome === defaultBranch)) {
      branchChoice.value = defaultBranch;
      void verifyRef(defaultBranch);
    }
  } catch (err) {
    refError.value = errorMessage(err);
  }
}

reload()
  .then(loadBranches)
  .catch((err) => (error.value = errorMessage(err)));

// Default branch state from the list (undefined while unknown): opens the prompt when it lacks scenarios.
const defaultBranchReady = computed(() => {
  const name = pageData.value?.projeto.branch_padrao;
  const b = branches.value?.find((x) => x.nome === name);
  return b?.verificada ? b.pronto : undefined;
});

function chooseBranch() {
  manualRef.value = '';
  void verifyRef(branchChoice.value);
}

function verifyManualRef() {
  branchChoice.value = '';
  void verifyRef(manualRef.value);
}

async function startTestForRef() {
  if (!refCheck.value?.pronto || !selectedRef.value) return;
  const refName = selectedRef.value;
  isCreatingUpload.value = true;
  refError.value = '';
  try {
    const upload = await sendJson<Upload>('POST', `${baseUrl}/envios`, { ref: refName });
    await router.push({
      path: `/envios/${encodeURIComponent(upload.id)}/configurar`,
      query: { ref: refName },
    });
  } catch (err) {
    refError.value = errorMessage(err);
  } finally {
    isCreatingUpload.value = false;
  }
}

function openRun(r: Run, ev: MouseEvent) {
  if ((ev.target as HTMLElement).closest('a, button, input, label')) return;
  if (window.getSelection()?.toString()) return;
  void router.push(`/execucoes/${r.id}`);
}

const tableEl = ref<HTMLElement | null>(null);
function moveRow(step: number) {
  const rows = tableEl.value?.querySelectorAll<HTMLElement>('tr[data-row]');
  if (!rows?.length) return;
  const current = Array.from(rows).indexOf(document.activeElement as HTMLElement);
  rows[neighborIndex(current, step, rows.length)]?.focus();
}

function openFocusedRow() {
  const active = document.activeElement;
  if (!(active instanceof HTMLElement) || !tableEl.value?.contains(active)) return;
  if (active.matches('tr[data-row]')) active.querySelector<HTMLAnchorElement>('a')?.click();
}

useShortcuts([
  { key: 'j', description: 'Próximo teste', action: () => moveRow(1) },
  { key: 'ArrowDown', description: 'Próximo teste', action: () => moveRow(1) },
  { key: 'k', description: 'Teste anterior', action: () => moveRow(-1) },
  { key: 'ArrowUp', description: 'Teste anterior', action: () => moveRow(-1) },
  { key: 'Enter', description: 'Abrir teste selecionado', action: openFocusedRow },
]);

const progressOf = (r: Run) => calculateProgress(r.barra, now.value);
const projectRuns = computed(() => formatList(pageData.value?.execucoes));
const verifiedScenarios = computed(() => formatList(refCheck.value?.cenarios));

function branchStatusLabel(b: RepoBranch) {
  if (b.pronto) return '✓ pronta';
  return b.verificada ? 'sem testes' : 'não verificada';
}

const newMemberLogin = ref('');
const memberNotice = ref('');
const isOwner = (id: number) => pageData.value?.dono?.id === id;

const joinProject = () => runAction(memberError, () => sendJson('POST', `${baseUrl}/participar`));

async function addMember() {
  const login = newMemberLogin.value.trim();
  if (!login) return;
  await runAction(memberError, async () => {
    await sendJson('POST', `${baseUrl}/membros`, { login });
    memberNotice.value = `${login} agora participa do projeto.`;
    newMemberLogin.value = '';
  });
}

function removeMember(id: number) {
  const self = id === currentUser.value?.id;
  const question = self ? 'Sair do projeto? Você deixa de poder alterar as configurações.' : 'Remover este membro do projeto?';
  if (!confirm(question)) return;
  memberNotice.value = '';
  return runAction(memberError, () => sendJson('DELETE', `${baseUrl}/membros/${id}`));
}

function runVersion(r: Run) {
  const prefix = r.branch ? `${r.branch}@` : '';
  return `${prefix}${(r.commit ?? '').slice(0, 7)}`;
}

const pollFrequencyLabel = computed(() => {
  const min = pageData.value?.projeto.intervalo_min;
  return min ? ` · a cada ${min} min` : ' · manual ou webhook';
});

const detectionSummary = computed(() => {
  const d = pageData.value?.envio?.deteccao;
  if (!d) return '';
  return (
    `Laravel ${d.laravel || '?'} · ${formatList(d.cenarios).length} cenário(s)` +
    (d.dockerfile ? ' · Dockerfile' : '') +
    (d.compose ? ` · ${d.compose.arquivo}` : '') +
    (d.montagem ? ' · montagem.json' : '')
  );
});

const savedSetupEnvironment = computed(() => {
  const m = pageData.value?.projeto.montagem;
  if (!m) return '';
  if (m.ambiente === 'compose') {
    return `compose do projeto (${m.compose_entrada ?? ''} → ${m.compose_artisan ?? ''})`;
  }
  if (m.ambiente === 'dockerfile') return 'Dockerfile do projeto';
  return `padrão, PHP ${m.php}`;
});

function intervalOptionLabel(v: number) {
  if (v === 0) return 'Só manual ou webhook';
  if (v === 1440) return 'Uma vez por dia';
  return `A cada ${v} min`;
}
</script>

<template>
  <template v-if="pageData">
    <div class="page-header">
      <div>
        <h1>{{ pageData.projeto.nome }}</h1>
        <p class="muted small">
          <code>{{ pageData.projeto.repo }}</code> · branch padrão {{ pageData.projeto.branch_padrao }}
          <template v-if="pageData.projeto.rodar_ao_atualizar"> · testa cada commit dessa branch</template>
        </p>
      </div>
      <div class="actions">
        <form @submit.prevent="syncProject">
          <button
            class="btn secondary"
            :disabled="pageData.sincronizando"
          >{{ pageData.sincronizando ? 'Buscando…' : 'Buscar atualizações' }}</button>
        </form>
      </div>
    </div>
    <div v-if="error" class="error">{{ error }}</div>
    <div v-if="pageData.projeto.erro" class="error">Falha ao buscar atualizações: {{ pageData.projeto.erro }}</div>

    <nav class="tabs mt-4 mb-5" aria-label="Seções do projeto">
      <button
        type="button"
        :aria-current="activeTab === 'project' ? 'page' : undefined"
        @click="activeTab = 'project'"
      >Projeto</button>
      <button
        type="button"
        :aria-current="activeTab === 'history' ? 'page' : undefined"
        @click="activeTab = 'history'"
      >Histórico</button>
    </nav>
    <ProjectHistory v-if="activeTab === 'history'" :project-id="id" />
    <template v-else>
      <Box title="Preparar o projeto" class="mb-5">
        <p v-if="defaultBranchReady === false" class="warning mt-0">
          <b>A branch {{ pageData.projeto.branch_padrao }} ainda não tem cenários em <code>lab-carga/</code>.</b>
          Crie-os com o prompt abaixo e faça commit e push nessa branch.<template
            v-if="pageData.projeto.rodar_ao_atualizar"> O primeiro teste roda sozinho quando eles chegarem.</template>
        </p>
        <p v-else class="muted small mt-0">Para criar ou ajustar os cenários de carga, use o prompt abaixo.</p>
        <ScenarioPrompt :open="defaultBranchReady === false" />
        <p class="mb-0">
          <a class="btn secondary" href="/modelo.zip">Baixar modelo</a> <RouterLink
            to="/ajuda"
          >Como funciona</RouterLink>
        </p>
      </Box>

      <Box title="Escolher a versão para testar" class="mb-5">
        <div class="grid grid-cols-1 md:grid-cols-[minmax(220px,1fr)_minmax(0,1.4fr)] gap-5">
          <section aria-label="Branch">
            <label for="branch-select" class="block text-[13px] font-medium mb-1.5">Branch</label>
            <select
              id="branch-select"
              v-model="branchChoice"
              :disabled="!branches?.length"
              @change="chooseBranch"
            >
              <option value="" disabled>{{ branches === null ? 'Carregando branches…' : 'Escolha uma branch' }}</option>
              <option v-for="b in formatList(branches)" :key="b.nome" :value="b.nome">
                {{ b.nome }} — {{ branchStatusLabel(b) }}
              </option>
            </select>
            <p v-if="branches && !branches.length" class="small muted">O repositório não tem branches publicadas.</p>
            <p class="small muted">A branch precisa ter cenários em <code>lab-carga/</code>.</p>
            <details class="mt-3">
              <summary class="small">Outra referência (tag ou commit)</summary>
              <form class="mt-2 flex gap-2" @submit.prevent="verifyManualRef">
                <input
                  id="manual-ref"
                  v-model="manualRef"
                  type="text"
                  placeholder="v1.0 ou SHA do commit"
                  aria-label="Tag ou commit"
                >
                <button class="btn secondary" :disabled="!manualRef.trim()">Verificar</button>
              </form>
            </details>
          </section>
          <section class="min-w-0 wrap-anywhere" aria-label="Versão selecionada" aria-live="polite">
            <p v-if="refError" class="error" role="alert">
              {{ refError }} <button
                v-if="branches === null"
                type="button"
                class="btn secondary small"
                @click="loadBranches"
              >Tentar novamente</button></p>
            <p v-if="isCheckingRef" class="muted" role="status">Verificando {{ selectedRef }}…</p>
            <p v-else-if="!refCheck && !refError" class="muted">Escolha uma branch para ver se ela está pronta para o teste.</p>
            <template v-else-if="refCheck">
              <h3 class="m-0 mb-2.5">{{ selectedRef }}</h3>
              <dl class="meta-list">
                <dt>Commit</dt>
                <dd><code>{{ refCheck.commit.slice(0, 10) }}</code> {{ refCheck.mensagem }}</dd>
                <dt>Autor</dt>
                <dd>{{ refCheck.autor || 'Não informado' }}<template v-if="refCheck.data"> · {{ formatDate(refCheck.data) }}</template></dd>
              </dl>
              <div v-if="verifiedScenarios.length" class="info-box">
                <p class="mt-0"><b>✓ Pronta para testar.</b> Fluxos encontrados em <code>lab-carga/</code>:
                  {{ verifiedScenarios.join(', ') }}.</p>
                <p class="small">
                  {{ refCheck.montagem ? '✓' : '–' }} <code>lab-carga/montagem.json</code> (opcional) ·
                  {{ refCheck.seeder ? '✓' : '–' }} <code>LabCargaSeeder</code> (recomendado)
                </p>
                <button
                  class="btn large"
                  type="button"
                  :disabled="!refCheck.pronto || isCreatingUpload"
                  @click="startTestForRef"
                >{{ isCreatingUpload ? 'Preparando…' : 'Configurar teste' }}</button>
              </div>
              <div v-else class="warning">
                <p class="mt-0"><b>Esta versão ainda não tem cenários de carga.</b>
                  A branch precisa destes arquivos:</p>
                <ul class="pl-5">
                  <li>✗ <code>lab-carga/&lt;fluxo&gt;.js</code>: um cenário k6 por fluxo (obrigatório; ex.: <code>lab-carga/login.js</code>)</li>
                  <li>{{ refCheck.montagem ? '✓' : '–' }} <code>lab-carga/montagem.json</code>: peças do ambiente (opcional)</li>
                  <li>{{ refCheck.seeder ? '✓' : '–' }} <code>database/seeders/LabCargaSeeder.php</code>: dados para o teste (recomendado)</li>
                </ul>
                <p class="mb-0">Crie-os com o prompt de <b>Preparar o projeto</b>, faça push e escolha a
                  branch de novo.</p>
              </div>
            </template>
          </section>
        </div>
      </Box>

      <div class="grid-2">
        <Box title="Código">
          <dl class="meta-list">
            <dt>Commit</dt>
            <dd>
              <template v-if="pageData.projeto.commit">
                <code>{{ pageData.projeto.commit.slice(0, 10) }}</code> {{ pageData.projeto.mensagem }}
              </template>
              <span v-else class="muted">{{ pageData.sincronizando ? 'Buscando…' : 'Ainda não buscado' }}</span>
            </dd>
            <dt>Atualizado</dt>
            <dd :title="formatDate(pageData.projeto.atualizado_em)">{{ formatRelative(pageData.projeto.atualizado_em, now) }}</dd>
            <dt>Última busca</dt>
            <dd>{{ formatDate(pageData.projeto.verificado_em) }}{{ pollFrequencyLabel }}</dd>
            <template v-if="pageData.envio">
              <dt>Detectado no código</dt>
              <dd>{{ detectionSummary }}</dd>
            </template>
          </dl>
        </Box>
        <Box title="Montagem salva do projeto">
          <p class="small muted">Ponto de partida dos testes deste repositório.</p>
          <template v-if="pageData.projeto.montagem">
            <dl class="meta-list">
              <dt>Ambiente</dt>
              <dd>{{ savedSetupEnvironment }}</dd>
              <dt>Banco</dt>
              <dd>
                {{ pageData.projeto.montagem.nome_banco }} · {{ pageData.projeto.montagem.cpu_banco }} CPU
                / {{ pageData.projeto.montagem.mem_banco }}
              </dd>
              <dt>PHP</dt>
              <dd>{{ pageData.projeto.montagem.cpu_app }} CPU / {{ pageData.projeto.montagem.mem_app }}</dd>
              <dt>Redis</dt>
              <dd>{{ pageData.projeto.montagem.redis ? pageData.projeto.montagem.nome_redis : 'desligado' }}</dd>
              <dt>Carga</dt>
              <dd>
                {{ formatLevels(pageData.projeto.montagem.niveis) }} usuários · {{ pageData.projeto.montagem.duracao }}
                · <span :title="formatList(pageData.projeto.montagem.cenarios).join(', ')">{{
                  formatScenarios(pageData.projeto.montagem.cenarios)
                }}</span>
              </dd>
            </dl>
            <form v-if="pageData.pode_editar" @submit.prevent="clearSavedSetup">
              <p v-if="setupError" class="error" role="alert">{{ setupError }}</p>
              <button class="btn secondary">Remover montagem salva</button>
            </form>
          </template>
          <p v-else class="small muted">Ainda não há montagem salva: os testes usam o que for detectado no código.
            Para salvar uma, marque a opção ao configurar um teste.</p>
        </Box>
      </div>

      <h2>Testes</h2>
      <div v-if="projectRuns.length" ref="tableEl" class="table-wrap">
        <table>
          <tr>
            <th>Quando</th>
            <th>Versão</th>
            <th>Resultado</th>
            <th>Usuários</th>
            <th>Quem</th>
            <th>Status</th>
          </tr>
          <tr
            v-for="r in projectRuns"
            :key="r.id"
            class="clickable"
            data-row
            tabindex="0"
            @click="openRun(r, $event)"
          >
            <td class="small" :title="formatDate(r.criada_em)">
              <RouterLink :to="`/execucoes/${r.id}`">{{ formatRelative(r.criada_em, now) }}</RouterLink>
            </td>
            <td class="small">
              <code v-if="r.commit">{{ runVersion(r) }}</code>
              <template v-else>zip</template>
            </td>
            <td>
              <template v-if="r.veredito">
                <Badge :level="r.veredito.nivel" /> <span class="small">{{ r.veredito.titulo }}</span>
              </template>
              <span v-else class="muted">–</span>
            </td>
            <td class="small">{{ formatLevels(r.parametros.niveis) }}</td>
            <td class="small">{{ r.solicitante }}</td>
            <td>
              <RunStatus :status="r.status" />
              <template v-if="r.status === 'executando'">{{ ' ' }}<span
                class="small muted"
              >{{ progressOf(r) }}%</span></template>
            </td>
          </tr>
        </table>
      </div>
      <p v-else class="muted">Nenhum teste executado para este projeto.</p>

      <Box title="Membros" class="mt-5">
        <p class="small muted">Todos veem e testam o projeto. Membros alteram as configurações; o dono e os
          administradores gerenciam os membros.</p>
        <p v-if="!pageData.dono" class="small muted">Projeto criado antes dos donos: compartilhado, qualquer pessoa altera.</p>
        <ul class="pl-5">
          <li v-for="m in pageData.membros" :key="m.id">
            {{ m.nome }} <span class="muted small">({{ m.login }})</span>
            <span v-if="isOwner(m.id)" class="small muted"> · dono</span>
            <button
              v-if="!isOwner(m.id) && (pageData.pode_gerenciar_membros || m.id === currentUser?.id)"
              type="button"
              class="btn danger small ml-2"
              @click="removeMember(m.id)"
            >{{ m.id === currentUser?.id ? 'Sair' : 'Remover' }}</button>
          </li>
          <li v-if="!pageData.membros.length" class="muted">Ninguém participa ainda.</li>
        </ul>
        <button
          v-if="!pageData.membro"
          type="button"
          class="btn"
          @click="joinProject"
        >Participar deste projeto</button>
        <form
          v-if="pageData.pode_gerenciar_membros"
          class="flex gap-2 items-center flex-wrap mt-3"
          @submit.prevent="addMember"
        >
          <input
            id="member-login"
            v-model="newMemberLogin"
            type="text"
            placeholder="login do usuário"
            aria-label="Login do usuário a adicionar"
            class="max-w-[260px]"
          >
          <button class="btn secondary" :disabled="!newMemberLogin.trim()">Adicionar membro</button>
          <span class="small" role="status">{{ memberNotice }}</span>
        </form>
        <p v-if="memberError" class="error" role="alert">{{ memberError }}</p>
      </Box>

      <p v-if="!pageData.pode_editar" class="small muted mt-5">Participe do projeto para alterar as configurações
        e ver a URL do webhook.</p>
      <details v-else class="mt-5">
        <summary>Configurações e webhook</summary>
        <form class="fields mt-3" @submit.prevent="saveSettings">
          <fieldset>
            <div class="field-row">
              <div class="field">
                <label class="title" for="nome">Nome</label>
                <input id="nome" v-model="form.nome" type="text" name="nome" required>
              </div>
            </div>
            <div class="field-row">
              <div class="field col-span-2">
                <label class="title" for="repo">Repositório</label>
                <input id="repo" v-model="form.repo" type="text" name="repo" required>
              </div>
              <div class="field">
                <label class="title" for="branch">Branch padrão</label>
                <input id="branch" v-model="form.branch_padrao" type="text" name="branch_padrao" required>
              </div>
            </div>
            <div class="field">
              <label class="title" for="acompanhar">Branches acompanhadas</label>
              <textarea id="acompanhar" v-model="trackedBranchesText" rows="3" name="acompanhar"></textarea>
              <div class="help">Uma por linha. Só elas recebem buscas periódicas e testes automáticos.</div>
            </div>
            <div class="field-row">
              <div class="field">
                <label class="title" for="banco">Banco</label>
                <select id="banco" v-model="form.banco" name="banco">
                  <option v-for="(v, k) in pageData.motores" :key="k" :value="k">{{ v }}</option>
                </select>
                <div v-if="pageData.projeto.detectar_banco" class="help">Será lido do <code>.env.example</code>
                  da branch padrão na primeira busca.</div>
              </div>
              <div class="field">
                <label class="title" for="intervalo">Buscar atualizações</label>
                <select id="intervalo" v-model="form.intervalo_min" name="intervalo">
                  <option v-for="v in intervals" :key="v" :value="v">{{ intervalOptionLabel(v) }}</option>
                </select>
              </div>
              <div class="field">
                <label class="title">&nbsp;</label>
                <label class="option">
                  <input v-model="form.rodar_ao_atualizar" type="checkbox" name="rodar_ao_atualizar" value="1">
                  <div>
                    <b>Testar a cada commit</b>
                    <span>Nas branches acompanhadas, usando a montagem salva do projeto.</span>
                  </div>
                </label>
              </div>
            </div>
            <p v-if="settingsError" class="error" role="alert">{{ settingsError }}</p>
            <button type="submit" class="btn">Salvar configurações</button>
          </fieldset>
        </form>
        <Box title="URL do webhook de push" class="mb-4">
          <p class="small">Cadastre no GitLab, GitHub ou Gitea (evento <i>push</i>) para buscar commits assim que
            forem enviados. A URL contém um token: trate-a como senha.</p>
          <div class="flex gap-2 items-center flex-wrap">
            <input id="webhook-url" type="text" :value="pageData.gancho" readonly aria-label="URL do webhook">
            <button
              type="button"
              class="btn secondary"
              @click="copyWebhookUrl"
            >{{ webhookCopied ? 'Copiado' : 'Copiar' }}</button>
          </div>
        </Box>
        <form v-if="pageData.pode_remover" @submit.prevent="deleteProject">
          <button class="btn danger">Remover projeto</button>
        </form>
      </details>
    </template>
  </template>
  <div v-else-if="error" class="error">{{ error }}</div>
  <p v-else class="muted">Carregando…</p>
</template>
