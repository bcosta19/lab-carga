import type { Level, LevelReport, ProgressBar, QueryGroup, ResourceUsage, RunStatus } from './types';

export const formatList = <T>(v: T[] | null | undefined): T[] => v ?? [];

const withComma = (s: string) => s.replace('.', ',');

export function formatMs(v: number): string {
  if (v >= 1000 && v % 1000 === 0) return `${(v / 1000).toFixed(0)} s`;
  if (v >= 1000) return `${withComma((v / 1000).toFixed(2))} s`;
  return `${v.toFixed(0)} ms`;
}

export function formatPct(v: number): string {
  if (Number.isInteger(v)) return `${v}%`;
  return `${withComma(v.toFixed(1))}%`;
}

export function formatBytes(v: number): string {
  if (v >= 2 ** 30) return `${withComma((v / 2 ** 30).toFixed(1))} GB`;
  if (v >= 2 ** 20) return `${(v / 2 ** 20).toFixed(0)} MB`;
  return `${(v / 2 ** 10).toFixed(0)} KB`;
}

export const formatMb = (n: number) => `${withComma((n / 2 ** 20).toFixed(1))} MB`;
export const formatDecimal = (v: number) => withComma(v.toFixed(1));
export const formatInteger = (v: number) => v.toFixed(0);

export function formatNumber(v: number, decimals: number): string {
  let text = v.toFixed(decimals);
  if (text.includes('.')) text = text.replace(/0+$/, '').replace(/\.$/, '');
  return withComma(text);
}

export const formatCores = (v: number) => withComma((v / 100).toFixed(1).replace(/\.0$/, ''));

const pad2 = (n: number) => String(n).padStart(2, '0');

export function formatDate(iso: string | undefined): string {
  if (!iso) return '–';
  const d = new Date(iso);
  const date = `${pad2(d.getDate())}/${pad2(d.getMonth() + 1)}/${d.getFullYear()}`;
  return `${date} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

export const formatLevels = (v: number[] | null) => formatList(v).join(', ');

export function formatScenarios(scenarios: string[] | null | undefined, limit = 3): string {
  const list = formatList(scenarios);
  if (list.length <= limit) return list.join(', ');
  const rest = list.length - limit;
  return `${list.slice(0, limit).join(', ')} (+${rest} ${rest === 1 ? 'cenário' : 'cenários'})`;
}

export function formatDuration(elapsedMs: number): string {
  let s = Math.max(0, Math.round(elapsedMs / 1000));
  const h = Math.floor(s / 3600);
  s -= h * 3600;
  const m = Math.floor(s / 60);
  s -= m * 60;
  if (h) return `${h}h${m}m${s}s`;
  if (m) return `${m}m${s}s`;
  return `${s}s`;
}

export function formatElapsed(
  start: string | undefined,
  end: string | undefined,
  nowMs: number,
): string {
  if (!start) return '';
  return formatDuration((end ? Date.parse(end) : nowMs) - Date.parse(start));
}

export function calculateProgress(bar: ProgressBar, nowMs: number): number {
  if (!bar.total) return 0;
  let done = bar.feito;
  if (bar.inicio) done += Math.min((nowMs - bar.inicio) / 1000, bar.est * 0.95);
  return Math.floor((done / bar.total) * 100);
}

const statusLabels: Record<RunStatus, string> = {
  na_fila: 'Na fila',
  executando: 'Rodando',
  concluida: 'Concluído',
  falhou: 'Falhou',
  cancelada: 'Cancelado',
  interrompida: 'Interrompido',
};
export const statusLabel = (s: RunStatus) => statusLabels[s] ?? s;

const levelLabels: Record<Level, [string, string]> = {
  ok: ['✓', 'Dentro da meta'],
  atencao: ['!', 'Atenção'],
  critico: ['✕', 'Abaixo da meta'],
  info: ['i', 'Informação'],
};
export const levelIcon = (level: Level) => levelLabels[level]?.[0] ?? '';
export const levelLabel = (level: Level) => levelLabels[level]?.[1] ?? '';

const serviceNames: Record<string, string> = {
  app: 'PHP (aplicação)',
  db: 'banco',
  web: 'nginx',
  worker: 'worker da fila',
  agendador: 'agendador (schedule:work)',
  redis: 'Redis',
  k6: 'gerador (k6)',
};
export function serviceLabel(name: string): string {
  if (serviceNames[name]) return serviceNames[name];
  if (name.startsWith('worker-')) return 'worker ' + name.split('-').slice(2).join('-');
  return name;
}

export const cpuUsagePct = (r: ResourceUsage) => (r.limite_cpu ? (r.cpu_med / r.limite_cpu) * 100 : 0);
export const memUsagePct = (r: ResourceUsage) => (r.limite_mem ? (r.mem_max / r.limite_mem) * 100 : 0);
export const findResource = (level: LevelReport, service: string) =>
  formatList(level.recursos).find((r) => r.servico === service);
export const queriesPerRequest = (level: LevelReport) =>
  level.requisicoes ? level.queries_total / level.requisicoes : 0;
export const avgQueryMs = (g: QueryGroup) => (g.execucoes ? (g.total_s / g.execucoes) * 1000 : 0);
export const rowsPerExecution = (g: QueryGroup) => (g.execucoes ? Math.floor(g.linhas / g.execucoes) : 0);

export function formatDelta(
  prev: number,
  curr: number,
  lowerIsBetter: boolean,
): { text: string; className: string } | null {
  if (prev === 0) return null;
  const pctDiff = ((curr - prev) / prev) * 100;
  let className = '';
  if (pctDiff <= -5 || pctDiff >= 5) className = pctDiff < 0 === lowerIsBetter ? 'better' : 'worse';
  const rounded = Math.round(pctDiff);
  return { text: `${rounded >= 0 ? '+' : ''}${rounded}%`, className };
}

export function formatRelative(iso: string | undefined, nowMs: number): string {
  if (!iso) return '–';
  const d = new Date(iso);
  const seconds = (nowMs - d.getTime()) / 1000;
  if (seconds < 60) return 'agora mesmo';
  if (seconds < 3600) return `há ${Math.floor(seconds / 60)} min`;
  const midnight = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const days = Math.round((midnight(new Date(nowMs)) - midnight(d)) / 86400000);
  if (days === 0) return `há ${Math.floor(seconds / 3600)} h`;
  if (days === 1) return 'ontem';
  if (days < 7) return `há ${days} dias`;
  return formatDate(iso);
}
