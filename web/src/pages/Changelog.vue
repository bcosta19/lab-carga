<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { errorMessage, fetchJson } from '../api';
import ReleaseContent, { type ReleaseBlock } from '../components/ReleaseContent.vue';

interface ReleaseSection {
  titulo: string;
  blocos: ReleaseBlock[];
}

interface ReleaseEntry {
  versao: string;
  data: string;
  secoes: ReleaseSection[];
  blocos: ReleaseBlock[];
  /** Newer than the installed version: a published release, only in main, or unknown. */
  pendente?: 'publicada' | 'main' | 'posterior';
}

interface VersionResponse {
  versao: string;
  changelog: ReleaseEntry[];
  /** Unreleased and not-installed entries were read from main on GitHub. */
  da_main: boolean;
  erro_main?: string;
}

const categories = ['Adicionado', 'Alterado', 'Corrigido', 'Removido'];

const data = ref<VersionResponse | null>(null);
const error = ref('');
const search = ref('');
const versionFilter = ref('');
const categoryFilter = ref('');

const pendingLabel = {
  publicada: 'Publicada, ainda não instalada',
  main: 'Na main, ainda não publicada',
  posterior: 'Mais nova que a instalada',
} as const;

function isUnreleased(version: string) {
  return version.toLocaleLowerCase('pt-BR') === 'não lançado';
}

function isCurrentVersion(version: string) {
  return !isUnreleased(version) && version.replace(/^v/, '') === data.value?.versao.replace(/^v/, '');
}

function categoryClass(title: string) {
  switch (title.toLocaleLowerCase('pt-BR')) {
    case 'adicionado': return 'category--added';
    case 'alterado': return 'category--changed';
    case 'corrigido': return 'category--fixed';
    case 'removido': return 'category--removed';
    default: return '';
  }
}

function formatDate(date: string) {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(date);
  return match ? `${match[3]}/${match[2]}/${match[1]}` : date;
}

// Case- and accent-insensitive, so "atualizacao" finds "atualização".
function normalize(text: string) {
  return text.normalize('NFD').replace(/\p{Diacritic}/gu, '').toLocaleLowerCase('pt-BR');
}

const terms = computed(() => normalize(search.value).split(/\s+/).filter(Boolean));

function matches(text: string) {
  const t = normalize(text);
  return terms.value.every((term) => t.includes(term));
}

// Keeps only the blocks (and list items) that contain every search term.
function filterBlocks(blocks: ReleaseBlock[]): ReleaseBlock[] {
  if (!terms.value.length) return blocks;
  const out: ReleaseBlock[] = [];
  for (const b of blocks) {
    if (b.tipo === 'lista') {
      const itens = (b.itens ?? []).filter(matches);
      if (itens.length) out.push({ ...b, itens });
    } else if (matches(b.texto ?? '')) {
      out.push(b);
    }
  }
  return out;
}

const isFiltering = computed(() => !!(terms.value.length || versionFilter.value || categoryFilter.value));

const visibleReleases = computed(() => {
  const list = data.value?.changelog ?? [];
  const out: ReleaseEntry[] = [];
  for (const release of list) {
    if (versionFilter.value && release.versao !== versionFilter.value) continue;
    const secoes = release.secoes
      .filter((s) => !categoryFilter.value || s.titulo === categoryFilter.value)
      .map((s) => ({ ...s, blocos: filterBlocks(s.blocos) }))
      .filter((s) => s.blocos.length);
    // The intro has no category: it only shows without a category filter.
    const blocos = categoryFilter.value ? [] : filterBlocks(release.blocos);
    if (isFiltering.value && !secoes.length && !blocos.length) continue;
    out.push({ ...release, secoes, blocos });
  }
  return out;
});

const matchCount = computed(() =>
  visibleReleases.value.reduce(
    (n, r) =>
      n + [...r.blocos, ...r.secoes.flatMap((s) => s.blocos)].reduce((m, b) => m + (b.tipo === 'lista' ? (b.itens?.length ?? 0) : 1), 0),
    0,
  ),
);

function clearFilters() {
  search.value = '';
  versionFilter.value = '';
  categoryFilter.value = '';
}

function eyebrow(release: ReleaseEntry) {
  if (isUnreleased(release.versao)) return data.value?.da_main ? 'Na main, ainda não publicado' : 'Em desenvolvimento';
  return 'Versão';
}

async function load() {
  error.value = '';
  try {
    data.value = await fetchJson<VersionResponse>('/api/versao');
  } catch (err) {
    error.value = errorMessage(err);
  }
}

onMounted(load);
</script>

<template>
  <div class="changelog">
    <header class="page-header">
      <div>
        <h1>Novidades</h1>
        <p class="muted">O que mudou em cada versão do lab-carga<template v-if="data?.da_main">, inclusive o que já
          está na main e ainda não chegou a este laboratório</template>.</p>
      </div>
      <span v-if="data" class="installed-version">versão instalada: {{ data.versao }}</span>
    </header>

    <div v-if="error" class="error" role="alert">Não foi possível carregar as novidades: {{ error }} <button
      type="button"
      class="btn small"
      @click="load"
    >Tentar novamente</button></div>
    <p v-else-if="!data" role="status">Carregando novidades...</p>
    <template v-else>
      <p v-if="data.erro_main" class="small muted">Não foi possível ver o que há de novo na main: {{ data.erro_main }}</p>
      <form class="filters" role="search" @submit.prevent>
        <label class="filters__search">
          <span class="sr-only">Buscar nas novidades</span>
          <input v-model="search" type="search" placeholder="Buscar por palavras (ex.: relatório, zip, SSH)">
        </label>
        <label>
          <span class="sr-only">Versão</span>
          <select v-model="versionFilter">
            <option value="">Todas as versões</option>
            <option v-for="r in data.changelog" :key="r.versao" :value="r.versao">
              {{ r.versao }}{{ r.pendente ? ' (não instalada)' : isCurrentVersion(r.versao) ? ' (atual)' : '' }}
            </option>
          </select>
        </label>
        <label>
          <span class="sr-only">Tipo de mudança</span>
          <select v-model="categoryFilter">
            <option value="">Todos os tipos</option>
            <option v-for="c in categories" :key="c" :value="c">{{ c }}</option>
          </select>
        </label>
        <button v-if="isFiltering" type="button" class="btn secondary small" @click="clearFilters">Limpar</button>
      </form>
      <p v-if="isFiltering" class="small muted" role="status">
        {{ matchCount }} {{ matchCount === 1 ? 'mudança encontrada' : 'mudanças encontradas' }}
        em {{ visibleReleases.length }} {{ visibleReleases.length === 1 ? 'versão' : 'versões' }}.
      </p>

      <p v-if="!data.changelog.length" class="muted">Nenhuma novidade registrada.</p>
      <p v-else-if="!visibleReleases.length" class="muted">Nada encontrado com esses filtros.</p>
      <div v-else class="release-list">
        <article
          v-for="release in visibleReleases"
          :key="release.versao"
          class="release"
          :class="{ 'release--featured': isUnreleased(release.versao) || isCurrentVersion(release.versao) || release.pendente }"
        >
          <header class="release__header">
            <div>
              <p class="release__eyebrow">{{ eyebrow(release) }}</p>
              <h2>{{ release.versao }}</h2>
            </div>
            <div class="release__meta">
              <span v-if="isUnreleased(release.versao)" class="release__badge release__badge--accent">Não lançado</span>
              <span v-if="release.pendente" class="release__badge release__badge--accent">{{ pendingLabel[release.pendente] }}</span>
              <span v-if="isCurrentVersion(release.versao)" class="release__badge release__badge--accent">Versão atual</span>
              <time v-if="release.data" class="release__badge" :datetime="release.data">{{ formatDate(release.data) }}</time>
            </div>
          </header>
          <div class="release__body">
            <ReleaseContent v-if="release.blocos.length" class="release__intro" :blocks="release.blocos" />
            <section v-for="sec in release.secoes" :key="sec.titulo" class="release__section">
              <h3><span class="category" :class="categoryClass(sec.titulo)">{{ sec.titulo }}</span></h3>
              <ReleaseContent :blocks="sec.blocos" />
            </section>
            <p v-if="!release.secoes.length && !release.blocos.length" class="muted">Nenhuma mudança registrada.</p>
          </div>
        </article>
      </div>
    </template>
  </div>
</template>

<style scoped>
.changelog { max-width: 860px; }
.installed-version {
  color: var(--faint);
  font: 500 11px/1.4 var(--font-mono);
  text-transform: uppercase;
  letter-spacing: .08em;
}
.release-list { display: grid; gap: 20px; }
.filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  margin-bottom: 16px;
}
.filters__search { flex: 1 1 280px; }
.filters__search input { width: 100%; }
.release {
  min-width: 0;
  overflow: hidden;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--card);
}
.release--featured { border-color: color-mix(in oklab, var(--accent) 40%, var(--border)); }
.release__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px;
  padding: 20px 24px;
  border-bottom: 1px solid var(--border);
  background: color-mix(in oklab, var(--accent) 5%, var(--card));
}
.release__eyebrow {
  margin: 0 0 5px;
  color: var(--muted);
  font: 500 10px/1.4 var(--font-mono);
  text-transform: uppercase;
  letter-spacing: .08em;
}
.release__header h2 { margin: 0; color: var(--text); font-size: 21px; line-height: 1.25; }
.release__meta { display: flex; flex-wrap: wrap; gap: 7px; }
.release__badge, .category {
  display: inline-flex;
  align-items: center;
  padding: 4px 9px;
  border-radius: 999px;
  background: var(--neutral);
  color: var(--muted);
  font: 600 11px/1.4 var(--font-mono);
}
.release__badge--accent { background: var(--accent-light); color: var(--accent); }
.release__body { padding: 4px 24px 24px; }
.release__intro { margin-top: 20px; }
.release__section { margin-top: 20px; }
.release__section + .release__section { padding-top: 20px; border-top: 1px solid var(--border); }
.release__section h3 { margin: 0 0 12px; line-height: 1; }
.category--added { background: var(--good-bg); color: var(--good-text); }
.category--changed { background: var(--info-bg); color: var(--info-text); }
.category--fixed { background: var(--warn-bg); color: var(--warn-text); }
.category--removed { background: var(--critical-bg); color: var(--critical-text); }
@media (max-width: 600px) {
  .release__header { padding: 16px; }
  .release__body { padding: 0 16px 20px; }
}
</style>
