<script setup lang="ts">
const X0 = 96;
const X1 = 1340;
const Y0 = 790;
const TARGET = 500;
const calcX = (u: number) => X0 + (X1 - X0) * u;
const calcP95 = (u: number) => Y0 - 700 * Math.pow(u, 3.4);
const calcThroughput = (u: number) => Y0 - 420 * (1 - Math.exp(-3.4 * u));

const tracePoints = (fn: (u: number) => number) =>
  Array.from({ length: 81 }, (_, i) => `${calcX(i / 80).toFixed(1)},${fn(i / 80).toFixed(1)}`).join(' ');

const p95Line = tracePoints(calcP95);
const throughputLine = tracePoints(calcThroughput);
const areaPoints = `${X0},${Y0} ${p95Line} ${X1},${Y0}`;

const levels = [1, 5, 10, 20, 50, 100, 200].map((users, i, all) => {
  const u = (i + 0.5) / all.length;
  return { users, x: calcX(u), y: calcP95(u), aboveTarget: calcP95(u) < TARGET };
});

const crossingX = calcX(Math.pow((Y0 - TARGET) / 700, 1 / 3.4));
const timeMarks = [
  { y: TARGET, label: '500 ms' },
  { y: 2 * TARGET - Y0, label: '1 s' },
];
</script>

<template>
  <svg
    class="block w-full h-full font-mono text-[11px] font-medium uppercase tracking-[0.08em] [&_text]:fill-[var(--faint)]"
    viewBox="0 0 1400 900"
    preserveAspectRatio="xMidYMid slice"
    aria-hidden="true"
  >
    <defs>
      <linearGradient id="load-curve-area" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="var(--accent)" stop-opacity=".16" />
        <stop offset="1" stop-color="var(--accent)" stop-opacity="0" />
      </linearGradient>
    </defs>
    <polygon fill="url(#load-curve-area)" :points="areaPoints" />
    <path fill="none" stroke="var(--border-strong)" stroke-width="1" :d="`M${X0} 70V${Y0}H${X1}`" />
    <g v-for="t in timeMarks" :key="t.y">
      <path fill="none" stroke="var(--border-strong)" stroke-width="1" :d="`M${X0 - 6} ${t.y}H${X0}`" />
      <text :x="X0 - 12" :y="t.y + 4" text-anchor="end">{{ t.label }}</text>
    </g>
    <g v-for="lvl in levels" :key="lvl.users">
      <path fill="none" stroke="var(--border-strong)" stroke-width="1" :d="`M${lvl.x} ${Y0}v6`" />
      <text :x="lvl.x" :y="Y0 + 24" text-anchor="middle">{{ lvl.users }}</text>
    </g>
    <text :x="X1" :y="Y0 + 48" text-anchor="end">usuários simultâneos</text>
    <path
      stroke="var(--muted)"
      stroke-width="1"
      stroke-dasharray="5 5"
      opacity=".6"
      :d="`M${X0} ${TARGET}H${X1}`"
    />
    <text style="fill: var(--muted)" :x="X1 - 8" :y="TARGET + 20" text-anchor="end">meta do p95</text>
    <polyline
      fill="none"
      stroke="var(--info)"
      stroke-width="1.5"
      stroke-linejoin="round"
      opacity=".55"
      :points="throughputLine"
      pathLength="1"
    />
    <text
      style="fill: var(--info); opacity: 0.8"
      :x="X1 - 8"
      :y="calcThroughput(1) - 12"
      text-anchor="end"
    >vazão · req/s</text>
    <polyline
      fill="none"
      stroke="var(--accent)"
      stroke-width="2"
      stroke-linejoin="round"
      :points="p95Line"
      pathLength="1"
    />
    <text
      style="fill: var(--accent)"
      :x="calcX(0.9) - 16"
      :y="calcP95(0.9) - 6"
      text-anchor="end"
    >p95</text>
    <path
      stroke="var(--accent)"
      stroke-width="1"
      stroke-dasharray="2 4"
      opacity=".7"
      :d="`M${crossingX} ${TARGET}V${Y0}`"
    />
    <text style="fill: var(--accent)" :x="crossingX - 10" :y="Y0 - 14" text-anchor="end">capacidade</text>
    <rect
      v-for="lvl in levels"
      :key="lvl.users"
      fill="var(--bg)"
      :stroke="lvl.aboveTarget ? 'var(--critical)' : 'var(--accent)'"
      stroke-width="1.5"
      :x="lvl.x - 3.5"
      :y="lvl.y - 3.5"
      width="7"
      height="7"
    />
  </svg>
</template>
