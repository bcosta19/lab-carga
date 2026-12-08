<script setup lang="ts">
import { computed, reactive } from 'vue';
import StageItem from './StageItem.vue';
import { formatElapsed, formatList } from '../format';
import { now } from '../clock';
import type { Stage } from '../types';

const props = defineProps<{ stages: Stage[] | null }>();

interface GroupedItem {
  stage: Stage;
  level: string;
}

type StageEntry =
  | { kind: 'single'; key: string; stage: Stage }
  | { kind: 'group'; key: string; scenario: string; items: GroupedItem[] };

const manualOpen = reactive<Record<string, boolean>>({});

function splitStageName(name: string): { scenario: string; level: string } | null {
  const sep = name.indexOf(' · ');
  if (sep <= 0) return null;
  return { scenario: name.slice(0, sep), level: name.slice(sep + 3) };
}

const entries = computed<StageEntry[]>(() => {
  const list = formatList(props.stages);
  const out: StageEntry[] = [];
  let i = 0;
  while (i < list.length) {
    const parsed = splitStageName(list[i]!.nome);
    if (!parsed) {
      out.push({ kind: 'single', key: `s-${i}`, stage: list[i]! });
      i++;
      continue;
    }
    const items: GroupedItem[] = [];
    let j = i;
    while (j < list.length) {
      const next = splitStageName(list[j]!.nome);
      if (!next || next.scenario !== parsed.scenario) break;
      items.push({ stage: list[j]!, level: next.level });
      j++;
    }
    if (items.length >= 2) {
      out.push({ kind: 'group', key: `g-${i}-${parsed.scenario}`, scenario: parsed.scenario, items });
    } else {
      out.push({ kind: 'single', key: `s-${i}`, stage: list[i]! });
    }
    i = j;
  }
  return out;
});

function groupStatus(items: GroupedItem[]): Stage['status'] {
  if (items.some((x) => x.stage.status === 'rodando')) return 'rodando';
  if (items.some((x) => x.stage.status === 'erro')) return 'erro';
  if (items.every((x) => x.stage.status === 'ok')) return 'ok';
  return 'pendente';
}

function statusSymbol(status: Stage['status']) {
  if (status === 'ok') return '✓';
  if (status === 'erro') return '✕';
  return '·';
}

function groupSummary(items: GroupedItem[]): string {
  const running = items.find((x) => x.stage.status === 'rodando');
  const doneCount = items.filter((x) => x.stage.status === 'ok').length;
  const errCount = items.filter((x) => x.stage.status === 'erro').length;
  if (running) return `rodando ${running.level} (${doneCount + 1}/${items.length})`;
  if (errCount > 0) return `${items.length} níveis · ${errCount} com erro`;
  const range = `${items[0]!.level} a ${items[items.length - 1]!.level}`;
  return doneCount === items.length ? `${items.length} níveis (${range}) · concluído` : `${items.length} níveis (${range})`;
}

function groupElapsed(items: GroupedItem[]): string {
  const firstStart = items.find((x) => x.stage.inicio)?.stage.inicio;
  if (!firstStart) return '';
  const hasRunning = items.some((x) => x.stage.status === 'rodando');
  const lastEnd = hasRunning ? undefined : [...items].reverse().find((x) => x.stage.fim)?.stage.fim;
  return formatElapsed(firstStart, lastEnd, now.value);
}

function isGroupOpen(key: string, items: GroupedItem[]): boolean {
  if (manualOpen[key] !== undefined) return manualOpen[key]!;
  return items.some((x) => x.stage.status === 'rodando' || x.stage.status === 'erro');
}

function onToggle(key: string, ev: Event) {
  manualOpen[key] = (ev.target as HTMLDetailsElement).open;
}
</script>

<template>
  <ol class="stages">
    <template v-for="entry in entries" :key="entry.key">
      <StageItem v-if="entry.kind === 'single'" :stage="entry.stage" />
      <li v-else class="stage-group-item" :class="groupStatus(entry.items)">
        <details
          class="stage-group"
          :open="isGroupOpen(entry.key, entry.items)"
          @toggle="onToggle(entry.key, $event)"
        >
          <summary class="stage-summary">
            <span class="stage-mark">
              <span
                v-if="groupStatus(entry.items) === 'rodando'"
                class="text-spinner"
                aria-label="Em andamento"
              ></span>
              <template v-else>{{ statusSymbol(groupStatus(entry.items)) }}</template>
            </span>
            <span class="stage-body">
              <span class="stage-row">
                <span>
                  {{ entry.scenario }}
                  <span class="muted small font-normal"> · {{ groupSummary(entry.items) }}</span>
                </span>
                <span class="stage-time">{{ groupElapsed(entry.items) }}</span>
              </span>
            </span>
          </summary>
          <ol class="stages stage-sublist">
            <StageItem
              v-for="(item, idx) in entry.items"
              :key="idx"
              :stage="item.stage"
              :label="item.level"
            />
          </ol>
        </details>
      </li>
    </template>
  </ol>
</template>
