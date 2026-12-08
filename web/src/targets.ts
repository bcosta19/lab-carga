import type { Targets } from './types';

// Targets part of the test form, edited by TargetsEditor.
export interface TargetGroupForm {
  nome: string;
  prefixo: string;
  p95: string;
}

export interface TargetsForm {
  targetP95: string;
  targetErrors: string;
  targetChecks: string;
  targetMax: string; // '' or 0: no limit
  targetGroups: TargetGroupForm[];
  productionPeak: string; // free text, context only
}

const parseNum = (v: string | number): number => {
  const t = String(v).trim().replace(',', '.');
  const n = t === '' ? 0 : Number(t);
  return Number.isFinite(n) ? n : 0;
};

export function targetsToForm(m: Targets): TargetsForm {
  return {
    targetP95: String(Math.round(m.p95_ms)),
    targetErrors: String(m.erros_pct),
    targetChecks: String(m.checks_pct),
    targetMax: m.max_ms ? String(Math.round(m.max_ms)) : '',
    targetGroups: (m.grupos ?? []).map((g) => ({ nome: g.nome, prefixo: g.prefixo, p95: String(Math.round(g.p95_ms)) })),
    productionPeak: m.pico_producao ?? '',
  };
}

// Groups without a name or prefix are left out (empty rows of the editor).
export function formToTargets(f: TargetsForm): Targets {
  const grupos = f.targetGroups
    .filter((g) => g.nome.trim() && g.prefixo.trim())
    .map((g) => ({ nome: g.nome.trim(), prefixo: g.prefixo.trim(), p95_ms: parseNum(g.p95) }));
  const productionPeak = f.productionPeak.trim();
  return {
    p95_ms: parseNum(f.targetP95),
    erros_pct: parseNum(f.targetErrors),
    checks_pct: parseNum(f.targetChecks),
    max_ms: parseNum(f.targetMax),
    grupos,
    ...(productionPeak ? { pico_producao: productionPeak } : {}),
  };
}
