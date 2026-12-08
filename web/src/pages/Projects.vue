<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRouter } from 'vue-router';
import { errorMessage, fetchJson } from '../api';
import { useShortcuts } from '../shortcuts';
import { formatList, formatRelative } from '../format';
import { now, useInterval } from '../clock';
import RepoLinkForm from '../components/RepoLinkForm.vue';
import type { ProjectsPage, Project } from '../types';

const router = useRouter();
const projects = ref<Project[] | null>(null);
const syncingId = ref('');
const error = ref('');
const showForm = ref(false);

const myProjects = computed(() => formatList(projects.value).filter((p) => p.meu));
const otherProjects = computed(() => formatList(projects.value).filter((p) => !p.meu));
const projectGroups = computed(() =>
  [
    { title: 'Meus projetos', list: myProjects.value },
    { title: myProjects.value.length ? 'Outros projetos' : '', list: otherProjects.value },
  ].filter((g) => g.list.length),
);

async function reload() {
  const page = await fetchJson<ProjectsPage>('/api/projetos');
  projects.value = formatList(page.projetos);
  syncingId.value = page.sincronizando;
  return page;
}

reload().catch((err) => (error.value = errorMessage(err)));

useInterval(
  () => 3000,
  () => (syncingId.value ? reload() : undefined),
);

function openProject(p: Project, ev: MouseEvent) {
  if ((ev.target as HTMLElement).closest('a, button, input, label')) return;
  if (window.getSelection()?.toString()) return;
  void router.push(`/projetos/${p.id}`);
}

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
  { key: 'j', description: 'Próximo projeto', action: () => moveRow(1) },
  { key: 'ArrowDown', description: 'Próximo projeto', action: () => moveRow(1) },
  { key: 'k', description: 'Projeto anterior', action: () => moveRow(-1) },
  { key: 'ArrowUp', description: 'Projeto anterior', action: () => moveRow(-1) },
  { key: 'Enter', description: 'Abrir projeto selecionado', action: openFocusedRow },
]);
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Projetos</h1>
      <p class="muted">Repositórios acompanhados pelo laboratório.</p>
    </div>
    <button v-if="projects?.length" type="button" class="btn" @click="showForm = !showForm">
      {{ showForm ? 'Fechar formulário' : 'Adicionar projeto' }}
    </button>
  </div>
  <div v-if="error" class="error">{{ error }}</div>

  <div v-if="!projects?.length || showForm" class="max-w-[760px] mb-6">
    <RepoLinkForm />
    <p class="small muted mt-3"><RouterLink :to="{ path: '/novo', query: { zip: '1' } }">Enviar um .zip em vez do
      link</RouterLink></p>
  </div>

  <div v-if="projects?.length" ref="tableEl">
    <template v-for="g in projectGroups" :key="g.title">
      <h2 v-if="g.title">{{ g.title }}</h2>
      <div class="table-wrap mb-5">
        <table>
          <tr>
            <th>Projeto</th>
            <th>Repositório</th>
            <th>Último commit</th>
            <th>Estado</th>
            <th>Buscar</th>
            <th>Teste automático</th>
          </tr>
          <tr
            v-for="p in g.list"
            :key="p.id"
            class="clickable [&_td_b]:font-medium"
            data-row
            tabindex="0"
            @click="openProject(p, $event)"
          >
            <td><RouterLink :to="`/projetos/${p.id}`"><b>{{ p.nome }}</b></RouterLink></td>
            <td class="small"><code>{{ p.repo }}</code> · {{ p.branch_padrao }}</td>
            <td class="small">
              <template v-if="p.commit">
                <code>{{ p.commit.slice(0, 7) }}</code> {{ p.mensagem }}<br>
                <span class="muted" :title="p.atualizado_em">{{ formatRelative(p.atualizado_em, now) }}</span>
              </template>
              <span v-else class="muted">{{ syncingId === p.id ? 'Buscando…' : 'Ainda não buscado' }}</span>
            </td>
            <td class="small">
              <span v-if="p.erro" class="error-pill" :title="p.erro">Erro na busca</span>
              <span v-else-if="syncingId === p.id" class="muted">Buscando…</span>
              <span v-else class="muted">Atualizado</span>
            </td>
            <td class="small">{{ p.intervalo_min ? `a cada ${p.intervalo_min} min` : 'manual ou webhook' }}</td>
            <td class="small">{{ p.rodar_ao_atualizar ? 'a cada commit' : 'não' }}</td>
          </tr>
        </table>
      </div>
    </template>
  </div>
  <p v-else-if="projects" class="muted">Nenhum projeto ainda.</p>
</template>
