<script setup lang="ts">
import {
  computed,
  nextTick,
  onMounted,
  onUnmounted,
  ref,
  shallowReactive,
  shallowRef,
  triggerRef,
  watch,
} from 'vue';
import { formatList, formatMb } from '../format';
import type { LogLine, LogRecord } from '../types';

const props = defineProps<{
  log: LogRecord;
  isApp?: boolean;
  isLive?: boolean;
  connectionText?: string;
  isDisconnected?: boolean;
}>();

const NOISE_PREF_KEY = 'lab-carga:ocultar-ruido';
const MAX_LINES = 20000;

interface LogSection {
  closed: boolean;
  current: boolean;
  manual: boolean;
  warnings: number;
  errors: number;
  lines: number;
}

interface LogItem {
  key: number;
  type: LogLine['tipo'] | 'omitido';
  time?: string;
  source?: string;
  text: string;
  section: LogSection | null;
  unmatched: boolean;
  isNew: boolean;
}

const bodyEl = ref<HTMLElement | null>(null);
const searchInputEl = ref<HTMLInputElement | null>(null);

function handleSearchShortcut(event: KeyboardEvent) {
  const target = event.target as HTMLElement | null;
  const hasModifier = event.altKey || event.ctrlKey || event.metaKey || event.isComposing;
  if (event.key !== '/' || hasModifier) return;
  if (target?.closest('input, textarea, select, button, a, [contenteditable="true"]')) return;
  event.preventDefault();
  searchInputEl.value?.focus();
}

const items = shallowRef<LogItem[]>([]);
const sections: LogSection[] = [];
let currentSectionItem: LogItem | null = null;
let nextKey = 0;
const counts = shallowReactive({ warnings: 0, errors: 0, noise: 0 });
const totalLines = ref(0);
const isPruned = ref(false);

const filterMode = ref('');
const hideNoise = ref(localStorage.getItem(NOISE_PREF_KEY) !== '0');
watch(hideNoise, (v) => localStorage.setItem(NOISE_PREF_KEY, v ? '1' : '0'));
const searchInput = ref('');
const searchTerm = ref('');
const showJumpBottom = ref(false);
const copyLabel = ref('Copiar');

const formatThousands = (n: number) => n.toLocaleString('pt-BR');
const viewerClasses = computed(() => [
  { 'with-sections': !props.isApp, 'hide-noise': hideNoise.value, searching: !!searchTerm.value },
  filterMode.value ? `f-${filterMode.value}` : '',
]);
const noiseToggleLabel = computed(() =>
  props.isApp ? 'Ocultar pilhas de chamadas' : 'Ocultar saída do Docker',
);
const noiseCountText = computed(() => (counts.noise ? `(${formatThousands(counts.noise)})` : ''));

const isNearBottom = (el: HTMLElement) => el.scrollHeight - el.scrollTop - el.clientHeight < 48;

const createItem = (l: {
  tipo: LogItem['type'];
  hora?: string;
  fonte?: string;
  texto: string;
}): LogItem => ({
  key: nextKey++,
  type: l.tipo,
  time: l.hora,
  source: l.fonte,
  text: l.texto,
  section: null,
  unmatched: false,
  isNew: false,
});

function matchSearch(it: LogItem) {
  if (!searchTerm.value || it.type === 'secao') {
    it.unmatched = false;
    return;
  }
  const haystack = `${it.time ?? ''}${it.source ?? ''}${it.text}`.toLowerCase();
  it.unmatched = !haystack.includes(searchTerm.value);
}

function indexItems(incoming: LogItem[]) {
  let warnings = 0;
  let errors = 0;
  let noise = 0;
  let count = 0;
  for (const it of incoming) {
    if (it.type === 'secao') {
      const sec: LogSection = {
        closed: false,
        current: false,
        manual: false,
        warnings: 0,
        errors: 0,
        lines: 0,
      };
      if (props.isLive) {
        const prev = currentSectionItem?.section;
        if (prev) {
          prev.current = false;
          if (!prev.manual && !prev.warnings && !prev.errors) prev.closed = true;
        }
        sec.current = true;
      }
      it.section = sec;
      sections.push(sec);
      currentSectionItem = it;
      continue;
    }
    const sec = currentSectionItem?.section ?? null;
    it.section = sec;
    if (it.type !== 'omitido') {
      count++;
      if (it.type === 'aviso') warnings++;
      else if (it.type === 'erro') errors++;
      else if (it.type === 'ruido') noise++;
      if (sec) {
        sec.lines++;
        if (it.type === 'aviso') sec.warnings++;
        else if (it.type === 'erro') sec.errors++;
      }
    }
    if (searchTerm.value) matchSearch(it);
  }
  const all = items.value;
  for (const it of incoming) all.push(it);
  if (warnings) counts.warnings += warnings;
  if (errors) counts.errors += errors;
  if (noise) counts.noise += noise;
  totalLines.value += count;
  pruneOldLines();
  triggerRef(items);
}

function pruneOldLines() {
  const all = items.value;
  const excess = all.length - MAX_LINES;
  if (excess <= 0) return;
  const rest = all.slice(excess);
  if (currentSectionItem && currentSectionItem.key < rest[0]!.key) rest.unshift(currentSectionItem);
  items.value = rest;
  isPruned.value = true;
}

indexItems(formatList(props.log.linhas).map(createItem));
if (!props.isLive) {
  for (const sec of sections.slice(0, -1)) if (!sec.warnings && !sec.errors) sec.closed = true;
}

let pendingNew: LogItem[] = [];
let newFlashTimer: number | undefined;

function appendLines(lines: LogLine[], truncated: boolean) {
  const el = bodyEl.value;
  const pinnedToBottom = !!el && isNearBottom(el);
  const incoming: LogItem[] = [];
  if (truncated) {
    const texto = '… trecho do log omitido (chegou rápido demais para o navegador)';
    incoming.push(createItem({ tipo: 'omitido', texto }));
  }
  for (const l of lines) incoming.push(createItem(l));
  if (!incoming.length) return;
  for (const it of incoming) {
    it.isNew = true;
    pendingNew.push(it);
  }
  indexItems(incoming);
  if (newFlashTimer === undefined) {
    newFlashTimer = window.setTimeout(() => {
      for (const it of pendingNew) it.isNew = false;
      pendingNew = [];
      newFlashTimer = undefined;
      triggerRef(items);
    }, 400);
  }
  void nextTick(() => {
    if (!el) return;
    if (pinnedToBottom) el.scrollTop = el.scrollHeight;
    else showJumpBottom.value = true;
  });
}

defineExpose({ appendLines });

async function setFilter(mode: string) {
  filterMode.value = mode;
  await nextTick();
  const el = bodyEl.value;
  if (el) el.scrollTop = props.isLive || !mode ? el.scrollHeight : 0;
}

let searchDebounce: number | undefined;
function onSearchInput() {
  clearTimeout(searchDebounce);
  searchDebounce = window.setTimeout(() => {
    searchTerm.value = searchInput.value.trim().toLowerCase();
    for (const it of items.value) matchSearch(it);
    triggerRef(items);
  }, 120);
}

function onSearchKeydown(ev: KeyboardEvent) {
  if (ev.key !== 'Escape') return;
  searchInput.value = '';
  onSearchInput();
}

function toggleSection(sec: LogSection) {
  sec.manual = true;
  sec.closed = !sec.closed;
  triggerRef(items);
}

function toggleAllSections(closed: boolean) {
  for (const sec of sections) {
    sec.manual = true;
    sec.closed = closed;
  }
  triggerRef(items);
}

const summaryText = computed(() => {
  const base = `${formatThousands(totalLines.value)} linhas`;
  if (!searchTerm.value) return base;
  let matched = 0;
  for (const it of items.value) if (it.type !== 'secao' && !it.unmatched) matched++;
  return `${formatThousands(matched)} de ${base} contêm “${searchTerm.value}”`;
});

function itemMemo(it: LogItem): unknown[] {
  const s = it.section;
  if (it.type === 'secao') return [s?.closed, s?.current, s?.warnings, s?.errors, s?.lines];
  return [it.unmatched, it.isNew, s?.closed];
}

function itemClasses(it: LogItem) {
  const s = it.section;
  if (it.type === 'secao') {
    return [
      'll-section',
      { closed: s?.closed, current: s?.current, 'no-warn': !s?.warnings, 'no-error': !s?.errors },
    ];
  }
  return ['ll', `t-${it.type}`, { collapsed: s?.closed, unmatched: it.unmatched, 'is-new': it.isNew }];
}

function sectionLineCount(sec: LogSection | null) {
  const n = sec?.lines ?? 0;
  return `${formatThousands(n)} linha${n === 1 ? '' : 's'}`;
}

function onScroll() {
  if (bodyEl.value && isNearBottom(bodyEl.value)) showJumpBottom.value = false;
}

function scrollToBottom() {
  const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  bodyEl.value?.scrollTo({
    top: bodyEl.value.scrollHeight,
    behavior: reducedMotion ? 'auto' : 'smooth',
  });
  showJumpBottom.value = false;
}

async function copyVisible() {
  const el = bodyEl.value;
  if (!el) return;
  const text = Array.from(el.children)
    .filter((c) => (c as HTMLElement).offsetParent !== null)
    .map(extractLineText)
    .join('\n');
  const ok = await copyTextToClipboard(text);
  copyLabel.value = ok ? 'Copiado ✓' : 'Não deu para copiar';
  setTimeout(() => (copyLabel.value = 'Copiar'), 2000);
}

function extractLineText(el: Element): string {
  if (el.classList.contains('ll-section')) return `\n######## ${el.querySelector('b')?.textContent ?? ''}`;
  if (el.classList.contains('t-omitido')) return el.textContent ?? '';
  return Array.from(el.children)
    .map((child) => child.textContent)
    .filter(Boolean)
    .join('  ');
}

async function copyTextToClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fallback below
  }
  const area = document.createElement('textarea');
  area.value = text;
  area.style.cssText = 'position:fixed;opacity:0';
  document.body.appendChild(area);
  area.select();
  const ok = document.execCommand('copy');
  area.remove();
  return ok;
}

let parentDetailsEl: HTMLDetailsElement | null = null;
function scrollWhenOpened() {
  if (parentDetailsEl?.open && bodyEl.value) bodyEl.value.scrollTop = bodyEl.value.scrollHeight;
}

onMounted(() => {
  const el = bodyEl.value;
  if (!el) return;
  el.scrollTop = el.scrollHeight;
  parentDetailsEl = el.closest('details');
  parentDetailsEl?.addEventListener('toggle', scrollWhenOpened);
});

onUnmounted(() => {
  parentDetailsEl?.removeEventListener('toggle', scrollWhenOpened);
  clearTimeout(searchDebounce);
  clearTimeout(newFlashTimer);
});
</script>

<template>
  <div class="log-viewer" :class="viewerClasses" @keydown="handleSearchShortcut">
    <div class="log-toolbar">
      <div class="filter-group" role="group" aria-label="Filtrar linhas">
        <button type="button" :class="{ active: filterMode === '' }" @click="setFilter('')">Tudo</button>
        <button
          v-if="!isApp"
          type="button"
          :class="{ active: filterMode === 'steps' }"
          title="Etapas, passos do laboratório, avisos e erros"
          @click="setFilter('steps')"
        >Resumo</button>
        <button
          type="button"
          :class="{ active: filterMode === 'warnings' }"
          @click="setFilter('warnings')"
        >Avisos <b data-count="warn" :class="{ has: counts.warnings > 0 }">{{ formatThousands(counts.warnings) }}</b></button>
        <button
          type="button"
          :class="{ active: filterMode === 'errors' }"
          @click="setFilter('errors')"
        >Erros <b data-count="error" :class="{ has: counts.errors > 0 }">{{ formatThousands(counts.errors) }}</b></button>
      </div>
      <label class="toggle-noise">
        <input v-model="hideNoise" type="checkbox">
        {{ noiseToggleLabel }}
        <span class="muted" data-count="noise" :class="{ has: counts.noise > 0 }">{{ noiseCountText }}</span>
      </label>
      <input
        ref="searchInputEl"
        v-model="searchInput"
        type="search"
        placeholder="Buscar no log…"
        aria-label="Buscar no log"
        @input="onSearchInput"
        @keydown="onSearchKeydown"
      >
      <span class="log-actions">
        <template v-if="!isApp">
          <button type="button" title="Abrir todas as etapas do log" @click="toggleAllSections(false)">Expandir tudo</button>
          <button type="button" title="Fechar todas as etapas do log" @click="toggleAllSections(true)">Recolher tudo</button>
        </template>
        <button
          type="button"
          title="Copiar para a área de transferência as linhas visíveis (respeita filtros e busca)"
          @click="copyVisible"
        >{{ copyLabel }}</button>
        <a
          :href="log.completo"
          target="_blank"
          rel="noopener"
          title="Abrir o arquivo de log inteiro, sem cortes, em outra aba"
        >Arquivo completo ↗</a>
      </span>
    </div>
    <div ref="bodyEl" class="log-body" tabindex="0" @scroll.passive="onScroll">
      <div v-if="log.omitido" class="ll t-omitido">… {{ formatMb(log.omitido) }} do começo omitidos.
        <a :href="log.completo" target="_blank" rel="noopener">Abrir o arquivo completo</a></div>
      <div v-else-if="isPruned" class="ll t-omitido">… linhas antigas removidas da tela; use o arquivo completo.</div>
      <div v-if="!items.length" class="ll t-omitido">Nenhuma linha ainda.</div>
      <div v-for="it in items" :key="it.key" v-memo="itemMemo(it)" :class="itemClasses(it)">
        <button
          v-if="it.type === 'secao'"
          type="button"
          class="ll-toggle"
          :aria-expanded="!it.section?.closed"
          @click="it.section && toggleSection(it.section)"
        >
          <span class="arrow">▾</span>
          <b>{{ it.text }}</b>
          <span class="ll-counts">
            <span v-if="it.section?.errors" class="c-error">✕ {{ it.section.errors }}</span>
            <span v-if="it.section?.warnings" class="c-warn">⚠ {{ it.section.warnings }}</span>
            <span>{{ sectionLineCount(it.section) }}</span>
          </span>
        </button>
        <template v-else-if="it.type !== 'omitido'">
          <span class="ll-time">{{ it.time }}</span>
          <span v-if="it.source" class="ll-source">{{ it.source }}</span>
          <span class="ll-text">{{ it.text }}</span>
        </template>
        <template v-else>{{ it.text }}</template>
      </div>
    </div>
    <div class="log-footer">
      <span class="muted">{{ summaryText }}</span>
      <span v-if="isLive" class="live-indicator" :class="{ disconnected: isDisconnected }">{{ connectionText ?? 'ao vivo' }}</span>
      <button type="button" class="log-jump-bottom" :hidden="!showJumpBottom" @click="scrollToBottom">↓ Ir para o fim</button>
    </div>
  </div>
</template>
