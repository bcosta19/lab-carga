<script setup lang="ts">
import { computed, ref } from 'vue';

export interface ChartSeries {
  name: string;
  points: [number, number][];
}

const props = defineProps<{
  title: string;
  unit: string;
  series: ChartSeries[];
  target: number;
  format: (v: number) => string;
}>();

const palette = ['#2a78d6', '#eb6834', '#1baf7a'];
const colorAt = (i: number) => palette[i % palette.length]!;
const visible = ref<boolean[]>([]);
const isActive = (i: number) => visible.value[i] ?? true;

function toggleSeries(i: number) {
  if (props.series.filter((_, j) => isActive(j)).length <= 1 && isActive(i)) return;
  visible.value[i] = !isActive(i);
}

const cursorX = ref<number | null>(null);
interface TooltipRow {
  name: string;
  value: string;
  color: string;
}

const withUnit = (v: number) => `${props.format(v)}${props.unit ? ` ${props.unit}` : ''}`;

const width = 560;
const height = 260;
const padLeft = 64;
const padRight = 92;
const padTop = 16;
const padBottom = 44;
const f1 = (v: number) => v.toFixed(1);

const tooltipPoint = computed(() => {
  if (cursorX.value === null) return null;
  let best: { x: number; distance: number; rows: TooltipRow[] } | null = null;
  const maxX = Math.max(0, ...props.series.flatMap((s) => s.points.map(([x]) => x)));
  for (const s of props.series) {
    for (const [x] of s.points) {
      const px = padLeft + (x / maxX) * (width - padLeft - padRight);
      const distance = Math.abs(px - cursorX.value);
      if (!best || distance < best.distance) best = { x, distance, rows: [] };
    }
  }
  if (!best) return null;
  best.rows = props.series.flatMap((s, i) => {
    if (!isActive(i)) return [];
    const pt = s.points.find(([x]) => x === best!.x);
    return pt ? [{ name: s.name, value: withUnit(pt[1]), color: colorAt(i) }] : [];
  });
  return best;
});

function onMouseMove(ev: MouseEvent) {
  const svg = ev.currentTarget as SVGSVGElement;
  const rect = svg.getBoundingClientRect();
  const x = ((ev.clientX - rect.left) / rect.width) * width;
  cursorX.value = Math.max(padLeft, Math.min(width - padRight, x));
}

const onMouseLeave = () => (cursorX.value = null);
const tooltipBoxX = computed(() => Math.min((cursorX.value ?? 0) + 8, width - 180));
const tooltipTextX = computed(() => Math.min((cursorX.value ?? 0) + 16, width - 172));

function niceStep(v: number): number {
  if (v <= 0) return 1;
  const pow = 10 ** Math.floor(Math.log10(v));
  for (const m of [1, 2, 2.5, 5, 10]) if (m * pow >= v) return m * pow;
  return 10 * pow;
}

const chartData = computed(() => {
  let maxX = 0;
  let maxY = props.target;
  const xs = new Set<number>();
  for (const s of props.series) {
    for (const [x, y] of s.points) {
      maxX = Math.max(maxX, x);
      maxY = Math.max(maxY, y);
      xs.add(x);
    }
  }
  if (maxX === 0 || maxY === 0) return null;
  const step = niceStep((maxY * 1.1) / 4);
  maxY = Math.ceil((maxY * 1.1) / step) * step;
  const divisions = Math.round(maxY / step);
  const px = (x: number) => padLeft + (x / maxX) * (width - padLeft - padRight);
  const py = (y: number) => height - padBottom - (y / maxY) * (height - padBottom - padTop);

  const grid = Array.from({ length: divisions + 1 }, (_, i) => {
    const v = step * i;
    return { y: f1(py(v)), text: props.format(v) };
  });
  const xAxis = [...xs].map((x) => ({ x: f1(px(x)), text: String(x) }));
  const targetLine =
    props.target > 0 ? { y: f1(py(props.target)), text: `meta ${props.format(props.target)}` } : null;

  const endLabels: { name: string; x: number; y: number }[] = [];
  const lines = props.series.flatMap((s, i) => {
    if (!isActive(i)) return [];
    const last = s.points[s.points.length - 1];
    if (last) endLabels.push({ name: s.name, x: px(last[0]) + 10, y: py(last[1]) });
    return [
      {
        color: colorAt(i),
        dashed: i >= palette.length ? '6 4' : undefined,
        points: s.points.map(([x, y]) => `${f1(px(x))},${f1(py(y))}`).join(' '),
        marks: s.points.map(([x, y]) => ({
          hint: `${s.name} · ${x} usuários: ${withUnit(y)}`,
          cx: f1(px(x)),
          cy: f1(py(y)),
        })),
      },
    ];
  });

  const finalLabels: { name: string; x: string; y: string }[] = [];
  if (props.series.length > 1 && props.series.length <= 4) {
    endLabels.sort((a, b) => a.y - b.y);
    for (let i = 1; i < endLabels.length; i++) {
      endLabels[i]!.y = Math.max(endLabels[i]!.y, endLabels[i - 1]!.y + 15);
    }
    for (const r of endLabels) finalLabels.push({ name: r.name, x: f1(r.x), y: f1(r.y) });
  }
  return { grid, xAxis, targetLine, lines, finalLabels };
});
</script>

<template>
  <figure v-if="chartData" class="chart">
    <figcaption>{{ title }}</figcaption>
    <div v-if="series.length > 1" class="legend">
      <button
        v-for="(s, i) in series"
        :key="i"
        type="button"
        :aria-pressed="isActive(i)"
        @click="toggleSeries(i)"
      >
        <i :style="{ background: colorAt(i) }"></i>{{ s.name }}
      </button>
    </div>
    <svg
      :viewBox="`0 0 ${width} ${height}`"
      role="img"
      :aria-label="title"
      @mousemove="onMouseMove"
      @mouseleave="onMouseLeave"
    >
      <line
        v-if="tooltipPoint && cursorX !== null"
        :x1="cursorX"
        :x2="cursorX"
        :y1="padTop"
        :y2="height - padBottom"
        class="guide"
      />
      <template v-for="(l, i) in chartData.grid" :key="'g' + i">
        <line :x1="padLeft" :x2="width - padRight" :y1="l.y" :y2="l.y" class="grid-line" />
        <text :x="padLeft - 8" :y="l.y" class="axis" text-anchor="end" dominant-baseline="middle">{{ l.text }}</text>
      </template>
      <text
        v-for="(x, i) in chartData.xAxis"
        :key="'x' + i"
        :x="x.x"
        :y="height - padBottom + 18"
        class="axis"
        text-anchor="middle"
      >{{ x.text }}</text>
      <text
        :x="(padLeft + width - padRight) / 2"
        :y="height - 6"
        class="axis"
        text-anchor="middle"
      >usuários simultâneos</text>
      <template v-if="chartData.targetLine">
        <line
          :x1="padLeft"
          :x2="width - padRight"
          :y1="chartData.targetLine.y"
          :y2="chartData.targetLine.y"
          class="target"
        />
        <text
          :x="width - padRight + 6"
          :y="chartData.targetLine.y"
          class="target-label"
          dominant-baseline="middle"
        >{{ chartData.targetLine.text }}</text>
      </template>
      <template v-for="(l, i) in chartData.lines" :key="'s' + i">
        <polyline
          :points="l.points"
          fill="none"
          :stroke="l.color"
          stroke-width="2"
          stroke-linejoin="round"
          :stroke-dasharray="l.dashed"
        />
        <g v-for="(p, j) in l.marks" :key="j" class="point">
          <title>{{ p.hint }}</title>
          <circle :cx="p.cx" :cy="p.cy" r="12" fill="transparent" />
          <circle :cx="p.cx" :cy="p.cy" r="4" :fill="l.color" stroke="var(--card, #fff)" stroke-width="2" />
        </g>
      </template>
      <text
        v-for="(r, i) in chartData.finalLabels"
        :key="'r' + i"
        :x="r.x"
        :y="r.y"
        class="series-label"
        dominant-baseline="middle"
      >{{ r.name }}</text>
      <g v-if="tooltipPoint" class="chart-tooltip">
        <rect :x="tooltipBoxX" y="18" width="170" :height="tooltipPoint.rows.length * 20 + 32" rx="4" />
        <text :x="tooltipTextX" y="35">{{ tooltipPoint.x }} usuários</text>
        <text
          v-for="(row, i) in tooltipPoint.rows"
          :key="row.name"
          :x="tooltipTextX"
          :y="55 + i * 20"
          :fill="row.color"
        >{{ row.name }}: {{ row.value }}</text>
      </g>
    </svg>
  </figure>
</template>
