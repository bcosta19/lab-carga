// Load profiles and situations of the test form, with the same rules as the server
// (internal/lab/runner.go): estimate, users split by weight and level limits.

export type LoadProfile = 'escada' | 'misto' | 'pico' | 'resistencia' | 'chegadas';
export type Situation = 'normal' | 'abertura' | 'sobrecarga' | 'hora';

export interface Choice<T extends string> {
  id: T;
  name: string;
  what: string;
  when: string;
}

export const PROFILES: Choice<LoadProfile>[] = [
  {
    id: 'escada',
    name: 'Escada (padrão)',
    what: 'Cada cenário sozinho, um nível de usuários simultâneos por rodada.',
    when: 'Para achar a capacidade de cada fluxo e comparar versões.',
  },
  {
    id: 'misto',
    name: 'Misto (tráfego real)',
    what: 'Todos os cenários ao mesmo tempo em cada nível, com os usuários divididos pelos pesos.',
    when: 'Para ver os fluxos disputando CPU, banco e cache, como em produção.',
  },
  {
    id: 'chegadas',
    name: 'Pessoas por minuto',
    what: 'Cada nível é quantas pessoas chegam por minuto, mesmo se o sistema ficar lento. Todos os cenários juntos, divididos pelos pesos.',
    when: 'Para dimensionar a produção pela procura (ex.: 44 mil pessoas na pior hora ≈ 733 por minuto).',
  },
  {
    id: 'pico',
    name: 'Pico',
    what: 'Cada rodada começa com 20% dos usuários, salta para o nível em 10 s e volta para 20%.',
    when: 'Para ver se a aplicação aguenta um surto (campanha, abertura de inscrições) e se recupera.',
  },
  {
    id: 'resistencia',
    name: 'Resistência',
    what: 'Um único nível mantido por 15 a 60 minutos.',
    when: 'Para achar vazamento de memória, filas que crescem e lentidão que aparece com o tempo.',
  },
];

export const SITUATIONS: Choice<Situation>[] = [
  {
    id: 'normal',
    name: 'Normal',
    what: 'Entrada gradual e depois o ritmo do nível pela rodada toda.',
    when: 'Um dia comum ou a pior hora estimada.',
  },
  {
    id: 'abertura',
    name: 'Abertura',
    what: 'Começa com 20% do ritmo por um terço da rodada e salta para o nível em 10 s.',
    when: 'Abertura de inscrições ou divulgação de resultado: muita gente de uma vez.',
  },
  {
    id: 'sobrecarga',
    name: 'Sobrecarga (2×)',
    what: 'Um terço no nível, um terço com o dobro e um terço de volta ao nível; cada fase é medida à parte.',
    when: 'Para saber se o sistema aguenta procura acima do previsto e volta ao normal depois.',
  },
  {
    id: 'hora',
    name: 'Uma hora seguida',
    what: 'Um único nível durante 60 minutos.',
    when: 'Para ver memória, filas e lentidão que só aparecem com o tempo.',
  },
];

export const PROFILE_IDS = PROFILES.map((x) => x.id);
export const SITUATION_IDS = SITUATIONS.map((x) => x.id);
export const SOAK_DURATIONS = ['15m', '30m', '60m'];

export interface LevelPreset {
  label: string;
  levels: string;
}

export const USER_PRESETS: LevelPreset[] = [
  { label: 'Leve: 1, 5, 10, 20', levels: '1, 5, 10, 20' },
  { label: 'Média: 5, 20, 50, 100', levels: '5, 20, 50, 100' },
  { label: 'Pesada: até 400', levels: '10, 50, 100, 200, 400' },
  { label: 'Muito pesada: até 800', levels: '50, 100, 200, 400, 800' },
];
export const SOAK_PRESETS: LevelPreset[] = [
  { label: '20 usuários', levels: '20' },
  { label: '50 usuários', levels: '50' },
  { label: '100 usuários', levels: '100' },
];
export const ARRIVAL_PRESETS: LevelPreset[] = [
  { label: 'Pequena: 30, 60, 120/min', levels: '30, 60, 120' },
  { label: 'Média: 60, 120, 240, 480/min', levels: '60, 120, 240, 480' },
  { label: 'Grande: até 1.000/min', levels: '125, 250, 500, 750, 1000' },
];
export const ARRIVAL_HOUR_PRESETS: LevelPreset[] = [
  { label: '100 pessoas/min', levels: '100' },
  { label: '300 pessoas/min', levels: '300' },
  { label: '600 pessoas/min', levels: '600' },
];

export const isArrivals = (profile: string) => profile === 'chegadas';
// Profiles with all scenarios in a single round per level.
export const isCombined = (profile: string) => profile === 'misto' || profile === 'chegadas';
// A single level: resistência and the hour of chegadas.
export const isSingleLevel = (profile: string, situation: string) =>
  profile === 'resistencia' || (isArrivals(profile) && situation === 'hora');

export const levelUnit = (profile: string) => (isArrivals(profile) ? 'pessoas/min' : 'usuários');

export function levelPresets(profile: string, situation: string): LevelPreset[] {
  if (isArrivals(profile)) return situation === 'hora' ? ARRIVAL_HOUR_PRESETS : ARRIVAL_PRESETS;
  return profile === 'resistencia' ? SOAK_PRESETS : USER_PRESETS;
}

export const durationSeconds = (d: string) => parseInt(d, 10) * (d.endsWith('m') ? 60 : 1);

// Rounds and minutes, as the server's progress estimate: build and preparation,
// then each round with its duration, ramp-up and 20 s of collection.
export function estimate(profile: string, scenarios: number, levels: number, duration: string, ramp: number) {
  if (!levels || !scenarios) return null;
  const rounds = (isCombined(profile) ? 1 : scenarios) * levels;
  const minutes = Math.ceil((rounds * (durationSeconds(duration) + (ramp || 0) + 20) + 240) / 60);
  return { rounds, minutes };
}

export const formatMinutes = (min: number) =>
  min < 90 ? `${min} minutos` : `${Math.floor(min / 60)} h ${min % 60 ? `${min % 60} min` : ''}`.trim();

// Splits a level among the scenarios by weight, as the server does (largest remainder, at least 1).
export function splitByWeight(level: number, weights: number[]): number[] {
  const w = weights.map((x) => Math.max(1, Math.trunc(x || 1)));
  const total = w.reduce((a, b) => a + b, 0);
  const shares = w.map((x) => (level * x) / total);
  const split = shares.map((x) => Math.max(1, Math.floor(x)));
  let sum = split.reduce((a, b) => a + b, 0);
  while (sum !== level) {
    let best = -1;
    let bestGap = 0;
    split.forEach((v, i) => {
      if (sum > level && v <= 1) return;
      const gap = sum > level ? v - shares[i]! : shares[i]! - v;
      if (best < 0 || gap > bestGap) [best, bestGap] = [i, gap];
    });
    if (best < 0) break;
    const step = sum < level ? 1 : -1;
    split[best] = split[best]! + step;
    sum += step;
  }
  return split;
}

// Load part of the test form, edited by LoadEditor.
export interface LoadForm {
  profile: LoadProfile;
  situation: Situation;
  weights: Record<string, number>;
  levels: string;
  duration: string;
  ramp: number;
}

export const parseLevels = (text: string) => text.split(/[ ,;]+/).filter(Boolean);

export function shortDiagnosticParams(scenariosCount: number, durations: string[], ramps: number[]) {
  return {
    profile: 'misto' as LoadProfile,
    levels: String(Math.max(10, scenariosCount)),
    duration: durations.includes('30s') ? '30s' : (durations[0] ?? '30s'),
    ramp: ramps.includes(5) ? 5 : (ramps.find((r) => r > 0) ?? ramps[0] ?? 0),
  };
}

export function isShortDiagnostic(form: LoadForm, scenariosCount: number, durations: string[], ramps: number[]): boolean {
  const target = shortDiagnosticParams(scenariosCount, durations, ramps);
  return (
    form.profile === target.profile &&
    parseLevels(form.levels).join(',') === target.levels &&
    form.duration === target.duration &&
    form.ramp === target.ramp
  );
}
