// Maps run configuration validation errors from the backend to the exact form field/section.

export type RunErrorField =
  | 'scenarios'
  | 'profile'
  | 'situation'
  | 'weights'
  | 'levels'
  | 'duration'
  | 'ramp'
  | 'seeder'
  | 'warmup'
  | 'environment'
  | 'compose'
  | 'port'
  | 'database'
  | 'dbImage'
  | 'dbTuning'
  | 'php'
  | 'fpm'
  | 'phpIni'
  | 'redisImage'
  | 'workers'
  | 'targets'
  | 'targetGroups'
  | 'envVars';

export type RunFieldErrors = Partial<Record<RunErrorField, string>>;

const ENVIRONMENT_FIELDS = new Set<RunErrorField>([
  'environment',
  'compose',
  'port',
  'database',
  'dbImage',
  'dbTuning',
  'php',
  'fpm',
  'phpIni',
  'redisImage',
  'workers',
]);

const TARGETS_FIELDS = new Set<RunErrorField>(['targets', 'targetGroups', 'envVars']);

// Ordered from most specific to most general so overlapping phrases match the exact control.
const ERROR_PATTERNS: readonly [string, RunErrorField][] = [
  ['cenário de aquecimento desconhecido', 'warmup'],
  ['aquecimento deve ser', 'warmup'],
  ['escolha ao menos um cenário', 'scenarios'],
  ['cenário desconhecido:', 'scenarios'],
  ['seeder inválido', 'seeder'],
  ['peso do cenário ', 'weights'],
  ['cada nível precisa de ao menos', 'levels'],
  ['no perfil misto cada nível precisa de ao menos', 'levels'],
  ['o perfil resistência usa um único nível', 'levels'],
  ['a situação uma hora seguida usa um único nível', 'levels'],
  ['níveis de carga', 'levels'],
  ['nível repetido:', 'levels'],
  ['pessoas por minuto fora do intervalo', 'levels'],
  ['usuários simultâneos fora do intervalo', 'levels'],
  ['duração de cada nível', 'duration'],
  ['a sobrecarga precisa de rodadas', 'duration'],
  ['perfil de carga inválido:', 'profile'],
  ['situação inválida:', 'situation'],
  ['entrada gradual', 'ramp'],
  ['grupos de metas', 'targetGroups'],
  ['grupo de metas inválido:', 'targetGroups'],
  ['metas inválidas', 'targets'],
  ['variável inválida', 'envVars'],
  ['variável sem', 'envVars'],
  ['valor inválido para ', 'envVars'],
  ['serviço de entrada', 'compose'],
  ['serviço do artisan', 'compose'],
  ['o serviço de entrada e o do artisan', 'compose'],
  ['o projeto não tem Dockerfile', 'environment'],
  ['o projeto não tem compose.yaml', 'environment'],
  ['o compose do projeto', 'environment'],
  ['ambiente inválido:', 'environment'],
  ['base da imagem inválida:', 'php'],
  ['versão do PHP inválida', 'php'],
  ['processos PHP-FPM', 'fpm'],
  ['diretiva do php.ini inválida:', 'phpIni'],
  ['no máximo 30 ajustes de banco', 'dbTuning'],
  ['ajuste do banco inválido:', 'dbTuning'],
  ['banco inválido:', 'database'],
  ['a imagem ', 'dbImage'],
  ['porta inválida', 'port'],
  ['workers da fila', 'workers'],
  ['worker inválido:', 'workers'],
  ['CPU inválida:', 'environment'],
  ['memória inválida:', 'environment'],
];

export function classifyRunError(
  message: string,
  images?: { dbImage: string; redisImage: string },
): RunErrorField | null {
  if (message.startsWith('imagem inválida:')) {
    if (images?.redisImage && message.includes(images.redisImage) && !message.includes(images.dbImage)) {
      return 'redisImage';
    }
    return 'dbImage';
  }
  for (const [pattern, field] of ERROR_PATTERNS) {
    if (message.includes(pattern)) return field;
  }
  return null;
}

export function isEnvironmentErrorField(field: RunErrorField): boolean {
  return ENVIRONMENT_FIELDS.has(field);
}

export function isTargetsErrorField(field: RunErrorField): boolean {
  return TARGETS_FIELDS.has(field);
}

// Scrolls smoothly to the first inline error inside `root` (or the page) and focuses its control.
export function focusFirstError(root: ParentNode = document): void {
  const errorEl = root.querySelector<HTMLElement>('[data-field-error]');
  if (!errorEl) return;
  errorEl.scrollIntoView({ behavior: 'smooth', block: 'center' });
  const field = errorEl.closest('.field, fieldset');
  const control = field?.querySelector<HTMLElement>('input, select, textarea');
  control?.focus({ preventScroll: true });
}
