<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';

export interface BrailleSeries {
  values: number[];
  gradient?: string;
  mirrored?: boolean;
}

const props = withDefaults(
  defineProps<{
    values?: number[];
    series?: BrailleSeries[];
    width?: number;
    height?: number;
    max?: number;
    mirrored?: boolean;
    filled?: boolean;
    label?: string;
  }>(),
  {
    values: () => [],
    series: () => [],
    width: 40,
    height: 4,
    mirrored: false,
    filled: true,
    label: 'Gráfico de histórico',
  },
);

const containerEl = ref<HTMLElement | null>(null);
const sampleCharEl = ref<HTMLElement | null>(null);
const measuredWidth = ref(0);
let observer: ResizeObserver | undefined;

function measure() {
  const w = containerEl.value?.clientWidth ?? 0;
  const charW = (sampleCharEl.value?.getBoundingClientRect().width ?? 0) / 10;
  if (w > 0 && charW > 0) measuredWidth.value = Math.max(1, Math.floor(w / charW));
}

onMounted(() => {
  observer = new ResizeObserver(measure);
  if (containerEl.value) observer.observe(containerEl.value);
  measure();
  document.fonts.ready.then(measure);
});

onUnmounted(() => observer?.disconnect());

const currentWidth = computed(() => {
  if (measuredWidth.value) return measuredWidth.value;
  return Number.isFinite(props.width) ? Math.max(1, Math.floor(props.width)) : 40;
});

const effectiveSeries = computed(() =>
  props.series.length
    ? props.series
    : [{ values: props.values, gradient: undefined, mirrored: undefined }],
);

const windows = computed(() =>
  effectiveSeries.value.map((s) =>
    s.values.slice(-currentWidth.value * 2).map((v) => (Number.isFinite(v) ? Math.max(0, v) : 0)),
  ),
);

const scaleMax = computed(() => {
  if (props.max && Number.isFinite(props.max) && props.max > 0) return props.max;
  return windows.value.reduce(
    (highest, vals) => vals.reduce((m, val) => Math.max(m, val), highest),
    0,
  );
});

const divisor = computed(() => scaleMax.value || 1);

const layers = computed(() => {
  const w = currentWidth.value;
  const h = Number.isFinite(props.height) ? Math.max(1, Math.floor(props.height)) : 4;
  const dotsX = w * 2;
  const dotsY = h * 4;
  const seriesList = effectiveSeries.value;
  const bits = [
    [1, 8],
    [2, 16],
    [4, 32],
    [64, 128],
  ];
  return windows.value.map((vals, idx) => {
    const cells = Array.from({ length: h }, () => new Uint8Array(w));
    const offset = dotsX - vals.length;
    const isMirrored = seriesList[idx]!.mirrored ?? props.mirrored;
    const baseLine = isMirrored ? 0 : dotsY - 1;
    for (let x = 0; x < dotsX; x++) {
      cells[Math.floor(baseLine / 4)]![Math.floor(x / 2)]! |= bits[baseLine % 4]![x % 2]!;
    }
    vals.forEach((val, pos) => {
      const x = offset + pos;
      const level = Math.max(1, Math.round(Math.min(1, val / divisor.value) * dotsY));
      const start = props.filled ? 0 : level - 1;
      for (let y = Math.max(0, start); y < level; y++) {
        const row = isMirrored ? y : dotsY - 1 - y;
        cells[Math.floor(row / 4)]![Math.floor(x / 2)]! |= bits[row % 4]![x % 2]!;
      }
    });
    return {
      gradient: seriesList[idx]!.gradient,
      rows: cells.map((row) => Array.from(row, (v) => String.fromCharCode(0x2800 + v)).join('')),
    };
  });
});

const layerStyle = (gradient?: string) => (gradient ? { '--chart-gradient': gradient } : undefined);
</script>

<template>
  <div ref="containerEl" class="braille-chart" role="img" :aria-label="label">
    <span ref="sampleCharEl" class="braille-chart__measure" aria-hidden="true">⣿⣿⣿⣿⣿⣿⣿⣿⣿⣿</span>
    <div
      v-for="(layer, idx) in layers"
      :key="idx"
      class="braille-chart__layer"
      :style="layerStyle(layer.gradient)"
      aria-hidden="true"
    >
      <div v-for="(row, rowIdx) in layer.rows" :key="rowIdx">{{ row }}</div>
    </div>
    <span v-if="$slots.scale" class="braille-chart__scale" aria-hidden="true">
      <slot name="scale" :max="scaleMax" />
    </span>
  </div>
</template>
