<script setup lang="ts">
import { computed, nextTick, reactive, ref, useTemplateRef, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { sendJson, errorMessage, fetchJson } from '../api';
import { formatList, formatMb, formatLevels, formatScenarios, formatDate } from '../format';
import Box from '../components/Box.vue';
import FieldError from '../components/FieldError.vue';
import Tooltip from '../components/Tooltip.vue';
import EnvironmentEditor from '../components/EnvironmentEditor.vue';
import LoadEditor from '../components/LoadEditor.vue';
import TargetsEditor from '../components/TargetsEditor.vue';
import {
  classifyRunError,
  focusFirstError,
  isEnvironmentErrorField,
  isTargetsErrorField,
  type RunErrorField,
  type RunFieldErrors,
} from '../runErrors';
import {
  PROFILES,
  PROFILE_IDS,
  SITUATIONS,
  SITUATION_IDS,
  estimate,
  formatMinutes,
  isArrivals,
  isCombined,
  levelUnit,
  parseLevels,
  type LoadForm,
  type LoadProfile,
  type Situation,
} from '../load';
import { formToTargets, targetsToForm, type TargetsForm } from '../targets';
import {
  PART_KEYS,
  isCandidateService,
  usableEnvironment,
  type EnvironmentParts,
} from '../environment';
import { setPageTitle } from '../title';
import type {
  ConfigOptions,
  ConfigurePage,
  Detection,
  ResolvedRunParams,
  RunParams,
  RunRequest,
  QueueWorker,
} from '../types';

const props = defineProps<{ id: string }>();

const route = useRoute();
const router = useRouter();

interface ConfigForm extends EnvironmentParts, LoadForm, TargetsForm {
  scenarios: string[];
  seeder: string;
  restoreDb: boolean;
  warmup: string;
  warmupScenario: string;
  saveSetup: boolean;
  envVars: string;
}

const pageData = ref<ConfigurePage | null>(null);
const detection = computed(() => pageData.value?.envio.deteccao);

const form = reactive<ConfigForm>({
  scenarios: [],
  levels: '',
  duration: '',
  ramp: 0,
  profile: 'escada',
  situation: 'normal',
  weights: {},
  seeder: '',
  restoreDb: false,
  warmup: 'frio',
  warmupScenario: '',
  environment: 'padrao',
  composeEntry: '',
  composeArtisan: '',
  port: '',
  https: false,
  database: '',
  dbImage: '',
  dbImageCustom: '',
  cpuDb: '',
  memDb: '',
  dbTuning: '',
  disableJit: false,
  php: '',
  base: '',
  cpuApp: '',
  memApp: '',
  fpm: '',
  disableKeepalive: false,
  phpIni: '',
  cpuWeb: '',
  memWeb: '',
  redis: false,
  redisImage: '',
  redisImageCustom: '',
  cpuRedis: '',
  memRedis: '',
  worker: false,
  workers: '',
  scheduler: false,
  saveSetup: true,
  targetP95: '',
  targetErrors: '',
  targetChecks: '',
  targetMax: '',
  targetGroups: [],
  productionPeak: '',
  envVars: '',
});

const openEnvironmentSection = ref(true);
const openTargetsSection = ref(false);
const error = ref('');
const submitError = ref('');
const isSubmitting = ref(false);
const envVarsTextarea = useTemplateRef<HTMLTextAreaElement>('envVarsEl');

interface FormValidationError {
  field: RunErrorField;
  message: string;
}

const fieldErrors = reactive<RunFieldErrors>({});

function clearFieldErrors() {
  for (const key of Object.keys(fieldErrors) as RunErrorField[]) {
    delete fieldErrors[key];
  }
  submitError.value = '';
}

const clearFieldOnEdit: [() => unknown, RunErrorField][] = [
  [() => form.scenarios, 'scenarios'],
  [() => form.profile, 'profile'],
  [() => form.situation, 'situation'],
  [() => form.weights, 'weights'],
  [() => form.levels, 'levels'],
  [() => form.duration, 'duration'],
  [() => form.ramp, 'ramp'],
  [() => form.seeder, 'seeder'],
  [() => [form.warmup, form.warmupScenario], 'warmup'],
  [
    () => [
      form.environment,
      form.base,
      form.cpuApp,
      form.memApp,
      form.cpuDb,
      form.memDb,
      form.cpuWeb,
      form.memWeb,
      form.cpuRedis,
      form.memRedis,
    ],
    'environment',
  ],
  [() => [form.composeEntry, form.composeArtisan], 'compose'],
  [() => form.port, 'port'],
  [() => form.database, 'database'],
  [() => [form.dbImage, form.dbImageCustom], 'dbImage'],
  [() => form.dbTuning, 'dbTuning'],
  [() => form.php, 'php'],
  [() => form.fpm, 'fpm'],
  [() => form.phpIni, 'phpIni'],
  [() => [form.redisImage, form.redisImageCustom], 'redisImage'],
  [() => form.workers, 'workers'],
  [() => [form.targetP95, form.targetErrors, form.targetChecks, form.targetMax], 'targets'],
  [() => form.targetGroups, 'targetGroups'],
  [() => form.envVars, 'envVars'],
];
for (const [source, field] of clearFieldOnEdit) {
  watch(
    source,
    () => {
      delete fieldErrors[field];
      submitError.value = '';
    },
    { deep: true },
  );
}

const pickValid = <T,>(value: T, options: T[]): T =>
  options.includes(value) ? value : (options[0] ?? value);

const detectedScenarios = computed(() => formatList(detection.value?.cenarios));
const detectedVars = computed(() => formatList(detection.value?.variaveis));
const detectedWorkerCount = computed(() => formatList(detection.value?.workers).length);

// variante:<name>: the parts of a variant of lab-carga/montagem.json, applied by the server.
type SetupMode = 'projeto' | 'personalizar' | `variante:${string}`;

function partsFromParams(p: RunParams, o: ConfigOptions, dt: Detection): EnvironmentParts {
  const cands = formatList(dt.compose?.servicos)
    .filter(isCandidateService)
    .map((s) => s.nome);
  const hasCatalogDb = o.imagens_banco.some((i) => i.imagem === p.banco_imagem);
  const hasCatalogRedis = o.imagens_redis.some((i) => i.imagem === p.redis_imagem);
  return {
    environment: p.ambiente,
    composeEntry: pickValid(p.compose_entrada ?? '', cands),
    composeArtisan: pickValid(p.compose_artisan ?? '', cands),
    port: String(p.porta_app),
    https: p.https,
    database: pickValid(p.banco, Object.keys(o.motores)),
    dbImage: hasCatalogDb ? p.banco_imagem : 'outra',
    dbImageCustom: hasCatalogDb ? '' : p.banco_imagem,
    cpuDb: pickValid(p.cpu_banco, o.cpus),
    memDb: pickValid(p.mem_banco, o.memorias),
    dbTuning: formatList(p.banco_ajustes).join('\n'),
    disableJit: p.sem_jit,
    php: pickValid(p.php, o.versoes_php),
    base: pickValid(p.base, ['debian', 'alpine']),
    cpuApp: pickValid(p.cpu_app, o.cpus),
    memApp: pickValid(p.mem_app, o.memorias),
    fpm: String(p.fpm_processos),
    disableKeepalive: !!p.sem_keepalive,
    phpIni: formatList(p.php_ini).join('\n'),
    cpuWeb: pickValid(p.cpu_web, o.cpus),
    memWeb: pickValid(p.mem_web, o.memorias_pequenas),
    redis: p.redis,
    redisImage: hasCatalogRedis ? p.redis_imagem : 'outra',
    redisImageCustom: hasCatalogRedis ? '' : p.redis_imagem,
    cpuRedis: pickValid(p.cpu_redis, o.cpus),
    memRedis: pickValid(p.mem_redis, o.memorias_pequenas),
    worker: p.worker,
    workers: formatList(p.workers)
      .map((w) => `${w.filas} ${w.cpu} ${w.mem}`)
      .join('\n'),
    scheduler: p.agendador,
  };
}

const currentParts = (): EnvironmentParts =>
  Object.fromEntries(PART_KEYS.map((k) => [k, form[k]])) as unknown as EnvironmentParts;
const sameParts = (a: EnvironmentParts, b: EnvironmentParts) => PART_KEYS.every((k) => a[k] === b[k]);

const setupMode = ref<SetupMode>('projeto');
// Parts detected in the project, restored when going back to "Seguir".
let projectParts: EnvironmentParts | null = null;
// Customization in progress, restored when returning to "Personalizar".
let customParts: EnvironmentParts | null = null;
// Parts of each variant, resolved by the server over the project's own setup.
let variantParts: Record<string, EnvironmentParts> = {};
let previousMode: SetupMode = 'projeto';
const selectedVariant = computed(() =>
  setupMode.value.startsWith('variante:') ? setupMode.value.slice('variante:'.length) : '',
);
const variants = computed(() =>
  formatList(detection.value?.variantes).filter((v) => !!pageData.value?.variantes?.[v.nome]),
);

function changeSetupMode() {
  if (!projectParts) return;
  if (previousMode === 'personalizar') customParts = currentParts();
  previousMode = setupMode.value;
  if (setupMode.value === 'projeto') {
    Object.assign(form, projectParts);
  } else if (selectedVariant.value) {
    Object.assign(form, variantParts[selectedVariant.value] ?? projectParts);
  } else if (customParts) {
    Object.assign(form, customParts);
  }
}

async function loadConfig() {
  try {
    const baseQuery =
      typeof route.query.base === 'string' ? `?base=${encodeURIComponent(route.query.base)}` : '';
    const pag = await fetchJson<ConfigurePage>(
      `/api/envios/${encodeURIComponent(props.id)}/configuracao${baseQuery}`,
    );
    const p = pag.parametros;
    const o = pag.opcoes;
    const dt = pag.envio.deteccao;
    const varsList = Object.entries(p.variaveis ?? {})
      .map(([k, v]) => `${k}=${v}`)
      .sort();
    const initialParts = partsFromParams(p, o, dt);
    projectParts = pag.padrao_projeto ? partsFromParams(pag.padrao_projeto, o, dt) : initialParts;
    variantParts = Object.fromEntries(
      Object.entries(pag.variantes ?? {}).map(([name, vp]) => [name, partsFromParams(vp, o, dt)]),
    );
    if (p.variante && variantParts[p.variante]) setupMode.value = `variante:${p.variante}`;
    else setupMode.value = sameParts(initialParts, projectParts) ? 'projeto' : 'personalizar';
    previousMode = setupMode.value;

    Object.assign(form, {
      scenarios: formatList(p.cenarios).filter((c) => formatList(dt.cenarios).includes(c)),
      levels: formatLevels(p.niveis),
      duration: pickValid(p.duracao, o.duracoes),
      ramp: pickValid(p.rampa_s, o.rampas),
      profile: pickValid((p.perfil || 'escada') as LoadProfile, PROFILE_IDS),
      situation: pickValid((p.situacao || 'normal') as Situation, SITUATION_IDS),
      weights: { ...(p.pesos ?? {}) },
      seeder: pickValid(p.seeder, [...formatList(dt.seeders), '']),
      restoreDb: p.restaurar_banco,
      warmup: p.aquecimento === 'quente' ? 'quente' : 'frio',
      warmupScenario: pickValid(p.cenario_aquecimento ?? '', ['', ...formatList(dt.cenarios)]),
      ...(p.variante && variantParts[p.variante] ? variantParts[p.variante]! : initialParts),
      saveSetup: true,
      ...targetsToForm(p.metas),
      envVars: varsList.join('\n'),
    } satisfies ConfigForm);

    openTargetsSection.value =
      varsList.length > 0 || formatList(dt.variaveis).length > 0 || formatList(p.metas.grupos).length > 0;
    pageData.value = pag;
    syncDbImageWithEngine();
    setPageTitle(`Configurar · ${pag.envio.projeto}`);
  } catch (err) {
    error.value = errorMessage(err);
  }
}

void loadConfig();

const effectiveEnvironment = computed(() => usableEnvironment(form.environment, detection.value));

function syncDbImageWithEngine() {
  const images = pageData.value?.opcoes.imagens_banco ?? [];
  const current = images.find((i) => i.imagem === form.dbImage);
  if (current && current.motor !== form.database) {
    form.dbImage = images.find((i) => i.motor === form.database)?.imagem ?? 'outra';
  }
}

watch(() => form.database, syncDbImageWithEngine);

const resolvedDbImage = computed(() =>
  form.dbImage === 'outra' ? form.dbImageCustom.trim() : form.dbImage,
);
const resolvedRedisImage = computed(() =>
  form.redisImage === 'outra' ? form.redisImageCustom.trim() : form.redisImage,
);

const dbDisplayName = computed(() => {
  const o = pageData.value?.opcoes;
  const found = o?.imagens_banco.find((i) => i.imagem === resolvedDbImage.value);
  return found ? found.nome : `${o?.motores[form.database] ?? ''} (${resolvedDbImage.value})`;
});

const redisDisplayName = computed(() => {
  const found = pageData.value?.opcoes.imagens_redis.find(
    (i) => i.imagem === resolvedRedisImage.value,
  );
  return found?.nome ?? resolvedRedisImage.value;
});

const environmentLabel = computed(() => {
  if (form.environment === 'compose') return 'compose do projeto';
  if (form.environment === 'dockerfile') return 'Dockerfile do projeto';
  return 'ambiente padrão';
});

const setupModeLabel = computed(() => {
  if (selectedVariant.value) return `variante ${selectedVariant.value}`;
  return setupMode.value === 'projeto' ? 'configuração do projeto' : 'personalizado';
});

const selectedPartsSummary = computed(() => {
  const parts = [environmentLabel.value, dbDisplayName.value];
  if (form.redis) parts.push(redisDisplayName.value);
  return parts.join(' · ');
});

const hasEnvExampleMismatch = computed(() => {
  const ex = detection.value?.banco_exemplo;
  return (
    !!ex &&
    ex !== form.database &&
    ex !== 'sqlite' &&
    !(ex === 'mysql' && form.database === 'mariadb')
  );
});

const frontendBadgeText = computed(() =>
  detection.value?.frontend ? 'Front-end com build (npm run build)' : 'Sem build de front-end',
);
const dockerfileBadgeText = computed(() =>
  detection.value?.dockerfile ? 'Dockerfile próprio' : 'Sem Dockerfile',
);
const composeBadgeText = computed(() => {
  const compose = detection.value?.compose;
  if (!compose) return 'Sem compose.yaml';
  return `${compose.arquivo} com ${formatList(compose.servicos).length} serviço(s)`;
});

// Read-only summary of "Seguir a configuração do projeto": what will be used and where it came from.
interface SetupLine {
  part: string;
  value: string;
  origin: string;
}
const SETUP_FILE = 'lab-carga/montagem.json';
const LAB_DEFAULT = 'padrão do laboratório';
// Keys pinned in lab-carga/montagem.json: the root ones, plus the chosen variant's.
const setupFileKeys = computed(() => {
  const keysOf = (m: unknown) => (m && typeof m === 'object' && !Array.isArray(m) ? Object.keys(m) : []);
  const variant = detection.value?.variantes?.find((v) => v.nome === selectedVariant.value);
  return [...keysOf(detection.value?.montagem), ...keysOf(variant?.montagem)];
});
const pinned = (...keys: string[]) => keys.some((k) => setupFileKeys.value.includes(k));
const variantOrigin = computed(() =>
  detection.value?.variantes?.find((v) => v.nome === selectedVariant.value)?.origem || SETUP_FILE,
);
function pinnedOrigin(...keys: string[]): string {
  const setup = detection.value?.variantes?.find((v) => v.nome === selectedVariant.value)?.montagem;
  return setup && typeof setup === 'object' && keys.some((k) => k in setup)
    ? variantOrigin.value : SETUP_FILE;
}
const processesText = (n: number, environment: string) =>
  n > 0 ? `${n} processos PHP` : environment === 'padrao'
    ? 'processos PHP automáticos (memória ÷ 64 MB)' : 'processos PHP no padrão da imagem';

const projectSetupLines = computed<SetupLine[]>(() => {
  const page = pageData.value;
  const dt = detection.value;
  if (!page || !dt) return [];
  const p: ResolvedRunParams =
    (selectedVariant.value && page.variantes?.[selectedVariant.value]) || page.padrao_projeto || page.parametros;
  const compose = dt.compose && !dt.compose.erro ? dt.compose : undefined;
  const composeFile = dt.compose?.arquivo ?? 'compose.yaml';
  const lines: SetupLine[] = [];

  if (p.ambiente === 'compose') {
    lines.push({
      part: 'Ambiente',
      value: `serviço ${p.compose_entrada} recebe as requisições na porta ${p.porta_app}; artisan roda em ${p.compose_artisan}`,
      origin: pinned('ambiente', 'compose_entrada', 'compose_artisan') ? pinnedOrigin('ambiente', 'compose_entrada', 'compose_artisan') : composeFile,
    });
  } else if (p.ambiente === 'dockerfile') {
    let origin = 'Dockerfile';
    if (pinned('ambiente')) origin = pinnedOrigin('ambiente');
    else if (dt.compose?.erro) origin = `Dockerfile (o ${composeFile} não pôde ser lido)`;
    lines.push({
      part: 'Ambiente',
      value: `imagem construída pelo Dockerfile do projeto, servindo na porta ${p.porta_app}${p.https ? ' (HTTPS)' : ''}`,
      origin,
    });
  } else {
    let origin = LAB_DEFAULT;
    if (pinned('ambiente')) origin = pinnedOrigin('ambiente');
    else if (dt.compose?.erro) origin = `${LAB_DEFAULT} (o ${composeFile} não pôde ser lido)`;
    lines.push({ part: 'Ambiente', value: 'nginx com HTTPS + PHP-FPM de produção, construído a partir do código', origin });
  }

  let dbOrigin = `motor escolhido no ${page.projeto ? 'projeto' : 'envio'}, versão ${LAB_DEFAULT}`;
  if (pinned('banco', 'banco_imagem', 'cpu_banco', 'mem_banco')) dbOrigin = pinnedOrigin('banco', 'banco_imagem', 'cpu_banco', 'mem_banco');
  else if (p.ambiente === 'compose' && compose?.banco_imagem === p.banco_imagem) dbOrigin = composeFile;
  lines.push({ part: 'Banco', value: `${p.nome_banco} · ${p.cpu_banco} CPU · ${p.mem_banco}`, origin: dbOrigin });

  const phpResources = `${p.cpu_app} CPU · ${p.mem_app} · ${processesText(p.fpm_processos, p.ambiente)}`;
  if (p.ambiente === 'padrao') {
    lines.push({
      part: 'PHP',
      value: `PHP ${p.php} (${p.base === 'alpine' ? 'Alpine' : 'Debian'}) · ${phpResources}`,
      origin: pinned('php', 'base', 'cpu_app', 'mem_app', 'fpm_processos')
        ? pinnedOrigin('php', 'base', 'cpu_app', 'mem_app', 'fpm_processos')
        : `versão sugerida pelo composer.json; recursos: ${LAB_DEFAULT}`,
    });
  } else {
    lines.push({
      part: 'PHP',
      value: `PHP da imagem do projeto · ${phpResources}`,
      origin: pinned('cpu_app', 'mem_app', 'fpm_processos') ? pinnedOrigin('cpu_app', 'mem_app', 'fpm_processos') : `recursos: ${LAB_DEFAULT}`,
    });
  }
  if (p.ambiente !== 'dockerfile') {
    lines.push({
      part: 'Servidor web',
      value: `${p.cpu_web} CPU · ${p.mem_web}`,
      origin: pinned('cpu_web', 'mem_web') ? pinnedOrigin('cpu_web', 'mem_web') : LAB_DEFAULT,
    });
  }

  let redisOrigin = p.redis ? 'dependências e .env.example do projeto' : LAB_DEFAULT;
  if (pinned('redis', 'redis_imagem', 'cpu_redis', 'mem_redis')) redisOrigin = pinnedOrigin('redis', 'redis_imagem', 'cpu_redis', 'mem_redis');
  else if (p.redis && compose?.redis_imagem && compose.redis_imagem === p.redis_imagem) redisOrigin = composeFile;
  lines.push({
    part: 'Redis',
    value: p.redis ? `${p.nome_redis} · ${p.cpu_redis} CPU · ${p.mem_redis}` : 'desligado',
    origin: redisOrigin,
  });

  const composeWorkers = formatList(dt.workers);
  let workers = 'desligados';
  if (p.worker && p.ambiente === 'compose') {
    workers = composeWorkers.length
      ? `serviços do compose (${composeWorkers.map((w) => w.filas).join('; ')})`
      : 'nenhum no compose';
  } else if (p.worker) {
    workers = formatList(p.workers)
      .map((w) => `${w.filas} (${w.cpu} CPU, ${w.mem})`)
      .join('; ');
  }
  let queuesOrigin = LAB_DEFAULT;
  if (pinned('worker', 'workers', 'agendador')) queuesOrigin = pinnedOrigin('worker', 'workers', 'agendador');
  else if (composeWorkers.length || dt.agendador) queuesOrigin = composeFile;
  lines.push({
    part: 'Filas',
    value: `workers: ${workers} · agendador ${p.agendador ? 'ligado' : 'desligado'}`,
    origin: queuesOrigin,
  });

  const tuning = [...formatList(p.banco_ajustes), ...formatList(p.php_ini)];
  if (tuning.length) lines.push({ part: 'Ajustes', value: tuning.join(', '), origin: pinnedOrigin('banco_ajustes', 'php_ini') });
  return lines;
});

const parsedLevelsList = computed(() => parseLevels(form.levels));
const checkedScenarios = computed(() =>
  detectedScenarios.value.filter((c) => form.scenarios.includes(c)),
);

const durationEstimate = computed(() =>
  estimate(form.profile, checkedScenarios.value.length, parsedLevelsList.value.length, form.duration, form.ramp),
);
const profileSummary = computed(() => {
  const name = PROFILES.find((x) => x.id === form.profile)?.name ?? form.profile;
  if (!isArrivals(form.profile)) return name;
  return `${name} · ${SITUATIONS.find((x) => x.id === form.situation)?.name ?? form.situation}`;
});

const scenariosSummary = computed(
  () => formatScenarios(checkedScenarios.value) || 'Nenhum selecionado',
);
const usersSummary = computed(() =>
  parsedLevelsList.value.length ? `${parsedLevelsList.value.join(', ')} ${levelUnit(form.profile)}` : 'Defina os níveis',
);
const estimateSummary = computed(() =>
  durationEstimate.value ? `Cerca de ${formatMinutes(durationEstimate.value.minutes)}` : 'Selecione cenários e níveis',
);
const phpSummary = computed(() => {
  const ver =
    (effectiveEnvironment.value || 'padrao') === 'padrao' ? `PHP ${form.php} (${form.base})` : 'PHP da imagem do projeto';
  const procs = parseNum(form.fpm) > 0 ? ` · ${Math.trunc(parseNum(form.fpm))} processos` : '';
  return `${ver} · ${form.cpuApp} CPU · ${form.memApp}${procs}`;
});
const redisSummary = computed(() => (form.redis ? redisDisplayName.value : 'Desligado'));
const submitButtonLabel = computed(() =>
  isSubmitting.value ? 'Colocando na fila…' : 'Rodar o teste',
);

function insertEnvVar(name: string, defaultValue: string) {
  const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  if (!new RegExp('^' + escaped + '=', 'm').test(form.envVars)) {
    form.envVars =
      (form.envVars.trim() ? form.envVars.trim() + '\n' : '') + name + '=' + defaultValue;
  }
  envVarsTextarea.value?.focus();
}

function parseNum(v: string | number): number {
  const t = String(v).trim().replace(',', '.');
  const n = t === '' ? 0 : Number(t);
  return Number.isFinite(n) ? n : 0;
}

function parseKeyValLines(text: string): string[] {
  const out: string[] = [];
  for (let line of text.split('\n')) {
    line = line.trim();
    if (!line || line.startsWith('#') || line.startsWith(';')) continue;
    const idx = line.indexOf('=');
    out.push(idx < 0 ? line : `${line.slice(0, idx).trim()}=${line.slice(idx + 1).trim()}`);
  }
  return out;
}

function buildPayload(): { params: RunParams; errors: FormValidationError[] } {
  const dt = detection.value;
  const errors: FormValidationError[] = [];

  const levelNums: number[] = [];
  for (const token of parsedLevelsList.value) {
    if (!/^[+-]?\d+$/.test(token)) {
      errors.push({
        field: 'levels',
        message: `usuários simultâneos: ${JSON.stringify(token)} não é um número`,
      });
      levelNums.length = 0;
      break;
    }
    levelNums.push(parseInt(token, 10));
  }

  const workers: QueueWorker[] = [];
  for (const line of form.workers.split('\n')) {
    const tokens = line.trim().split(/\s+/).filter(Boolean);
    if (!tokens.length || tokens[0]!.startsWith('#')) continue;
    workers.push({
      filas: tokens[0]!,
      cpu: tokens.length > 1 ? tokens[1]!.replace(',', '.') : '0.5',
      mem: tokens.length > 2 ? tokens[2]!.toLowerCase() : '512m',
    });
  }

  const varsMap: Record<string, string> = {};
  for (let line of form.envVars.split('\n')) {
    line = line.trim();
    if (!line || line.startsWith('#')) continue;
    const idx = line.indexOf('=');
    if (idx < 0) {
      errors.push({ field: 'envVars', message: `variável sem '=': ${JSON.stringify(line)}` });
      continue;
    }
    varsMap[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
  }

  const hasValidCompose = !!dt?.compose && !dt.compose.erro;
  const params: RunParams = {
    cenarios: checkedScenarios.value,
    niveis: levelNums,
    duracao: form.duration,
    rampa_s: Math.trunc(parseNum(form.ramp)),
    perfil: form.profile,
    pesos: isCombined(form.profile)
      ? Object.fromEntries(checkedScenarios.value.map((c) => [c, Math.trunc(form.weights[c] || 1)]))
      : undefined,
    situacao: isArrivals(form.profile) ? form.situation : undefined,
    seeder: form.seeder,
    restaurar_banco: form.restoreDb,
    aquecimento: form.warmup,
    cenario_aquecimento: form.warmupScenario,
    php: form.php,
    cpu_app: form.cpuApp,
    mem_app: form.memApp,
    cpu_banco: form.cpuDb,
    mem_banco: form.memDb,
    fpm_processos: Math.trunc(parseNum(form.fpm)),
    worker: form.worker,
    workers,
    agendador: form.scheduler,
    sem_jit: form.disableJit,
    redis: form.redis,
    porta_app: Math.trunc(parseNum(form.port)),
    https: form.https,
    metas: formToTargets(form),
    variaveis: varsMap,
    ambiente: effectiveEnvironment.value as RunParams['ambiente'],
    banco: form.database,
    banco_imagem: resolvedDbImage.value,
    banco_ajustes: parseKeyValLines(form.dbTuning),
    redis_imagem: resolvedRedisImage.value,
    cpu_redis: form.cpuRedis,
    mem_redis: form.memRedis,
    cpu_web: form.cpuWeb,
    mem_web: form.memWeb,
    php_ini: parseKeyValLines(form.phpIni),
    base: form.base,
    compose_entrada: hasValidCompose ? form.composeEntry : '',
    compose_artisan: hasValidCompose ? form.composeArtisan : '',
    sem_keepalive: !!dt?.apache && form.disableKeepalive,
    variante: selectedVariant.value || undefined,
  };
  return { params, errors };
}

async function submitRun() {
  const { params, errors } = buildPayload();
  clearFieldErrors();
  if (errors.length) {
    for (const e of errors) {
      const prev = fieldErrors[e.field];
      fieldErrors[e.field] = prev ? `${prev}; ${e.message}` : e.message;
      if (isTargetsErrorField(e.field)) openTargetsSection.value = true;
    }
    await nextTick();
    focusFirstError();
    return;
  }
  const requestBody: RunRequest = {
    parametros: params,
    salvar_montagem: !!pageData.value?.projeto && form.saveSetup,
    branch: typeof route.query.ref === 'string' ? route.query.ref : undefined,
  };
  isSubmitting.value = true;
  try {
    const url = `/api/envios/${encodeURIComponent(props.id)}/execucoes`;
    const { id } = await sendJson<{ id: string }>('POST', url, requestBody);
    await router.push(`/execucoes/${id}`);
  } catch (err) {
    const msg = errorMessage(err);
    const field = classifyRunError(msg, {
      dbImage: resolvedDbImage.value,
      redisImage: resolvedRedisImage.value,
    });
    if (field) {
      fieldErrors[field] = msg;
      if (isEnvironmentErrorField(field)) {
        openEnvironmentSection.value = true;
        setupMode.value = 'personalizar';
      }
      if (isTargetsErrorField(field)) {
        openTargetsSection.value = true;
      }
    } else {
      submitError.value = msg;
    }
    isSubmitting.value = false;
    await nextTick();
    focusFirstError();
  }
}
</script>

<template>
  <template v-if="pageData && detection">
    <ol v-if="!pageData.envio.commit" class="steps">
      <li class="done">1. Enviar o projeto</li>
      <li class="current">2. Configurar o teste</li>
      <li>3. Resultado</li>
    </ol>
    <h1>{{ pageData.envio.projeto }}</h1>
    <p class="muted small">
      <template v-if="pageData.envio.commit">
        <RouterLink :to="`/projetos/${pageData.envio.repositorio}`">repositório</RouterLink>
        · {{ pageData.envio.arquivo }} · {{ pageData.envio.mensagem }}
      </template>
      <template v-else>{{ pageData.envio.arquivo }} ({{ formatMb(pageData.envio.tamanho) }})</template>
      · enviado por {{ pageData.envio.solicitante }} em {{ formatDate(pageData.envio.criado_em) }}
    </p>
    <div v-if="error" class="error">{{ error }}</div>

    <Box title="O que encontramos no projeto" class="mb-4">
      <div class="detected mt-2">
        <span>Laravel {{ detection.laravel || '?' }}</span>
        <span>PHP exigido: {{ detection.php_requisito || 'não informado' }}</span>
        <span :class="{ no: !detection.frontend }">{{ frontendBadgeText }}</span>
        <span>{{ formatList(detection.seeders).length }} seeder(s)</span>
        <span>{{ detectedScenarios.length }} cenário(s) k6</span>
        <span :class="{ no: !detection.dockerfile }">{{ dockerfileBadgeText }}</span>
        <span :class="{ no: !detection.compose }">{{ composeBadgeText }}</span>
        <span v-if="detection.montagem">Montagem fixada em lab-carga/montagem.json</span>
        <span v-if="detection.redis">Usa Redis</span>
        <span v-if="detectedWorkerCount">{{ detectedWorkerCount }} worker(s) de fila no compose.yaml</span>
        <span v-if="detection.agendador">Agendador (schedule:work)</span>
      </div>
      <p v-for="(a, i) in formatList(detection.avisos)" :key="i" class="small text-warn-text">⚠ {{ a }}</p>
      <p v-if="hasEnvExampleMismatch" class="small text-warn-text">⚠ O .env.example usa <code>{{ detection.banco_exemplo }}</code>,
        mas a peça de banco escolhida é {{ pageData.opcoes.motores[form.database] }}.
        Se estiver errado, troque em Peças do ambiente → Personalizar.</p>
    </Box>

    <div class="grid gap-5 items-start lg:grid-cols-[minmax(0,1fr)_280px]">
      <form id="form" class="fields min-w-0" @submit.prevent="submitRun">
        <fieldset>
          <legend>O que testar</legend>
          <FieldError :message="fieldErrors.scenarios" />
          <div v-if="detectedScenarios.length > 1" class="flex gap-2 mb-2.5">
            <button
              type="button"
              class="btn secondary small"
              @click="form.scenarios = [...detectedScenarios]"
            >Selecionar todos</button>
            <button type="button" class="btn secondary small" @click="form.scenarios = []">Limpar seleção</button>
          </div>
          <div class="field options">
            <label v-for="c in detectedScenarios" :key="c" class="option">
              <input v-model="form.scenarios" type="checkbox" name="cenario" :value="c">
              <div>
                <b>{{ c }}</b>
                <span>lab-carga/{{ c }}.js</span>
              </div>
            </label>
          </div>
        </fieldset>

        <LoadEditor
          :form="form"
          :scenarios="checkedScenarios"
          :durations="pageData.opcoes.duracoes"
          :ramps="pageData.opcoes.rampas"
          :errors="fieldErrors"
        />

        <fieldset>
          <legend>Dados do banco</legend>
          <div class="field-row">
            <div class="field">
              <label class="title" for="seeder">Seeder que cria a massa de dados</label>
              <select id="seeder" v-model="form.seeder" name="seeder">
                <option v-for="s in formatList(detection.seeders)" :key="s" :value="s">{{ s }}</option>
                <option value="">Nenhum (só as migrations)</option>
              </select>
              <FieldError :message="fieldErrors.seeder" />
              <div class="help">Roda depois de <code>php artisan migrate</code>.
                Use volumes parecidos com os de produção.</div>
            </div>
            <div class="field">
              <label class="title">&nbsp;</label>
              <label class="option">
                <input v-model="form.restoreDb" type="checkbox" name="restaurar" value="1">
                <div>
                  <b>Restaurar o banco antes de cada rodada</b>
                  <span>Toda rodada parte dos mesmos dados, o que deixa os resultados comparáveis.</span>
                </div>
              </label>
              <label class="title" for="aquecimento">Primeiro acesso de cada rodada
                <Tooltip metric="aquecimento" /></label>
              <select id="aquecimento" v-model="form.warmup" name="aquecimento">
                <option value="frio">Medir sem aquecer após a restauração</option>
                <option value="quente">Aquecer antes de medir</option>
              </select>
              <p class="help">O aquecimento fica fora das métricas.</p>
              <label class="title" for="cenario_aquecimento">Fluxo de aquecimento</label>
              <select id="cenario_aquecimento" v-model="form.warmupScenario" name="cenario_aquecimento">
                <option value="">Mesmo cenário medido</option>
                <option v-for="c in detectedScenarios" :key="c" :value="c">{{ c }}</option>
              </select>
              <FieldError :message="fieldErrors.warmup" />
            </div>
          </div>
        </fieldset>

        <details
          :open="openEnvironmentSection"
          @toggle="openEnvironmentSection = ($event.target as HTMLDetailsElement).open"
        >
          <summary>Peças do ambiente ({{ setupModeLabel }}): {{ selectedPartsSummary }}</summary>
          <div class="options field mt-3 sm:grid-cols-2" role="radiogroup" aria-label="Como montar o ambiente">
            <label class="option">
              <input v-model="setupMode" type="radio" name="modo_ambiente" value="projeto" @change="changeSetupMode">
              <div>
                <b>Seguir a configuração do projeto (recomendado)</b>
                <span>O compose, se foi entendido; senão o Dockerfile; senão o ambiente padrão. Mais o que
                  estiver em <code>lab-carga/montagem.json</code>.</span>
              </div>
            </label>
            <label class="option">
              <input v-model="setupMode" type="radio" name="modo_ambiente" value="personalizar" @change="changeSetupMode">
              <div>
                <b>Personalizar</b>
                <span>Troque banco, PHP, servidor web, Redis, filas e recursos.</span>
              </div>
            </label>
            <label v-for="v in variants" :key="v.nome" class="option">
              <input
                v-model="setupMode"
                type="radio"
                name="modo_ambiente"
                :value="`variante:${v.nome}`"
                @change="changeSetupMode"
              >
              <div>
                <b>{{ v.nome === 'homolog-suposicao' ? 'Como homolog (suposição)' : `Variante ${v.nome}` }}</b>
                <span>{{ v.descricao || 'Sem descrição.' }} Origem: {{ v.origem || SETUP_FILE }}.
                  O laboratório não verifica a infraestrutura real.</span>
              </div>
            </label>
          </div>

          <div v-if="setupMode !== 'personalizar'" id="montagem-projeto">
            <dl class="meta-list text-[13.5px]">
              <template v-for="l in projectSetupLines" :key="l.part">
                <dt>{{ l.part }}</dt>
                <dd>{{ l.value }} <span class="muted small">· {{ l.origin }}</span></dd>
              </template>
            </dl>
            <p class="help">Para trocar alguma peça, escolha <b>Personalizar</b>.</p>
          </div>

          <EnvironmentEditor
            v-else
            :form="form"
            :options="pageData.opcoes"
            :detection="detection"
            :errors="fieldErrors"
          />
          <label v-if="pageData.projeto" class="option mb-[18px]">
            <input v-model="form.saveSetup" type="checkbox" name="salvar_montagem" value="1">
            <div>
              <b>Salvar como montagem do projeto {{ pageData.projeto.nome }}</b>
              <span>Os próximos testes do repositório, inclusive os automáticos, partem desta configuração.</span>
            </div>
          </label>
        </details>

        <details
          :open="openTargetsSection"
          @toggle="openTargetsSection = ($event.target as HTMLDetailsElement).open"
        >
          <summary>Metas e variáveis de ambiente</summary>
          <TargetsEditor :form="form" :errors="fieldErrors" />
          <fieldset>
            <legend>Variáveis de ambiente</legend>
            <div v-if="detectedVars.length" class="field">
              <div class="title text-[13px] font-medium mb-1.5">Variáveis que o projeto lê</div>
              <div class="help m-0 mb-2">Encontradas nos seeders e nos cenários. Clique para adicionar abaixo.
                As com ⚠ não têm valor padrão.</div>
              <div class="chips">
                <button
                  v-for="v in detectedVars"
                  :key="v.nome"
                  type="button"
                  :title="`Usada em: ${v.onde}`"
                  :class="{ '!border-warn !bg-warn-bg !text-warn-text': !v.tem_padrao }"
                  @click="insertEnvVar(v.nome, v.padrao)"
                >
                  <template v-if="!v.tem_padrao">⚠ </template>{{ v.nome }}<template v-if="v.tem_padrao">
                    {{ ' ' }}<span class="muted">= {{ v.padrao }}</span>
                  </template>
                </button>
              </div>
            </div>
            <div class="field">
              <label class="title" for="variaveis">Variáveis deste teste</label>
              <textarea
                id="variaveis"
                ref="envVarsEl"
                v-model="form.envVars"
                name="variaveis"
                rows="4"
                placeholder="LAB_USUARIOS=5000&#10;SENHA=password"
                aria-describedby="variaveis-ajuda"
              ></textarea>
              <FieldError :message="fieldErrors.envVars" />
              <div id="variaveis-ajuda" class="help">Uma por linha, <code>CHAVE=valor</code>.
                Chegam à aplicação, ao seeder e aos cenários k6 (<code>__ENV.SENHA</code>).
                Banco, <code>APP_KEY</code> e modo produção são definidos pelo laboratório.</div>
            </div>
          </fieldset>
        </details>

        <div v-if="submitError" data-field-error class="error" role="alert">{{ submitError }}</div>
        <p class="mt-5">
          <button type="submit" class="btn large" :disabled="isSubmitting">{{ submitButtonLabel }}</button>
        </p>
      </form>
      <aside class="lg:sticky lg:top-[calc(var(--header-h,56px)+16px)]" aria-label="Resumo do teste">
        <Box title="Resumo do teste">
          <dl
            class="meta-list !grid-cols-1 !gap-0.5 text-[13.5px] [&_dd]:mb-2.5 [&_dd]:font-medium [&_dd]:wrap-anywhere [&_dt]:font-mono [&_dt]:text-[10.5px] [&_dt]:uppercase [&_dt]:tracking-[.08em]"
          >
            <dt>Cenários</dt>
            <dd>{{ scenariosSummary }}</dd>
            <dt>Perfil</dt>
            <dd>{{ profileSummary }}</dd>
            <dt>Carga</dt>
            <dd>{{ usersSummary }}</dd>
            <dt>Por rodada</dt>
            <dd>{{ form.duration }} · entrada em {{ form.ramp }} s</dd>
            <dt>Rodadas</dt>
            <dd>{{ durationEstimate?.rounds ?? 0 }}</dd>
            <dt>Estimativa</dt>
            <dd>{{ estimateSummary }}</dd>
            <dt>Ambiente</dt>
            <dd>{{ environmentLabel }} · {{ setupModeLabel }}</dd>
            <dt>Banco</dt>
            <dd>{{ dbDisplayName }}</dd>
            <dt>PHP</dt>
            <dd>{{ phpSummary }}</dd>
            <dt>Redis</dt>
            <dd>{{ redisSummary }}</dd>
            <dt>Metas</dt>
            <dd>p95 ≤ {{ form.targetP95 }} ms<template v-if="parseNum(form.targetMax) > 0"> · nenhum acima de
              {{ form.targetMax }} ms</template><template v-if="form.targetGroups.length"> ·
              {{ form.targetGroups.length }} meta(s) por tipo de acesso</template>
              · erros ≤ {{ form.targetErrors }}% · verificações ≥ {{ form.targetChecks }}%</dd>
          </dl>
          <p class="text-[12px] text-faint">O primeiro build pode demorar mais.</p>
          <button form="form" type="submit" class="btn w-full mt-3" :disabled="isSubmitting">{{ submitButtonLabel }}</button>
          <p v-if="submitError" class="text-critical-text text-[13px] mt-2 mb-0" role="alert">{{ submitError }}</p>
        </Box>
      </aside>
    </div>
  </template>
  <div v-else-if="error" class="error">{{ error }}</div>
  <p v-else class="muted">Carregando…</p>
</template>
