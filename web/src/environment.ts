import type { ComposeService, Detection } from './types';

// Environment parts of the test form: fixed by "Seguir a configuração do projeto",
// edited in "Personalizar".
export interface EnvironmentParts {
  environment: string;
  composeEntry: string;
  composeArtisan: string;
  port: string;
  https: boolean;
  database: string;
  dbImage: string;
  dbImageCustom: string;
  cpuDb: string;
  memDb: string;
  dbTuning: string;
  disableJit: boolean;
  php: string;
  base: string;
  cpuApp: string;
  memApp: string;
  fpm: string;
  disableKeepalive: boolean;
  phpIni: string;
  cpuWeb: string;
  memWeb: string;
  redis: boolean;
  redisImage: string;
  redisImageCustom: string;
  cpuRedis: string;
  memRedis: string;
  worker: boolean;
  workers: string;
  scheduler: boolean;
}

export const PART_KEYS = [
  'environment', 'composeEntry', 'composeArtisan', 'port', 'https',
  'database', 'dbImage', 'dbImageCustom', 'cpuDb', 'memDb', 'dbTuning', 'disableJit',
  'php', 'base', 'cpuApp', 'memApp', 'fpm', 'disableKeepalive', 'phpIni',
  'cpuWeb', 'memWeb', 'redis', 'redisImage', 'redisImageCustom', 'cpuRedis', 'memRedis',
  'worker', 'workers', 'scheduler',
] as const satisfies readonly (keyof EnvironmentParts)[];

// Services that can receive requests or run artisan (not the database nor Redis).
export const isCandidateService = (s: ComposeService) => s.papel !== 'db' && s.papel !== 'redis';

// The chosen environment if this project supports it; '' otherwise.
export function usableEnvironment(environment: string, dt?: Detection): string {
  const valid = ['padrao'];
  if (dt?.dockerfile) valid.push('dockerfile');
  if (dt?.compose && !dt.compose.erro) valid.push('compose');
  return valid.includes(environment) ? environment : '';
}
