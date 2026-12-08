export type Level = 'ok' | 'atencao' | 'critico' | 'info';
export type RunStatus = 'na_fila' | 'executando' | 'concluida' | 'falhou' | 'cancelada' | 'interrompida';
export type Environment = 'padrao' | 'dockerfile' | 'compose';

export interface TargetGroup {
  nome: string;
  prefixo: string;
  p95_ms: number;
}

export interface Targets {
  p95_ms: number;
  erros_pct: number;
  checks_pct: number;
  // No request above this (ms); 0 or missing: no limit.
  max_ms?: number;
  // p95 per kind of access: requests whose name starts with prefixo.
  grupos?: TargetGroup[] | null;
  // Real production peak described by the user (context only, not evaluated).
  pico_producao?: string;
}

export interface QueueWorker {
  filas: string;
  cpu: string;
  mem: string;
}

export interface RunParams {
  cenarios: string[] | null;
  niveis: number[] | null;
  duracao: string;
  rampa_s: number;
  seeder: string;
  restaurar_banco: boolean;
  aquecimento: string;
  cenario_aquecimento?: string;
  php: string;
  cpu_app: string;
  mem_app: string;
  cpu_banco: string;
  mem_banco: string;
  fpm_processos: number;
  worker: boolean;
  workers: QueueWorker[] | null;
  agendador: boolean;
  sem_jit: boolean;
  redis: boolean;
  porta_app: number;
  https: boolean;
  metas: Targets;
  variaveis: Record<string, string> | null;
  ambiente: Environment;
  banco: string;
  banco_imagem: string;
  banco_ajustes: string[] | null;
  redis_imagem: string;
  cpu_redis: string;
  mem_redis: string;
  cpu_web: string;
  mem_web: string;
  php_ini: string[] | null;
  base: string;
  compose_entrada?: string;
  compose_artisan?: string;
  sem_keepalive?: boolean;
  // Load profile: escada (default, also when missing), misto, pico or resistencia.
  perfil?: string;
  // misto and chegadas profiles: weight of each scenario in the split.
  pesos?: Record<string, number>;
  // chegadas profile: normal, abertura, sobrecarga or hora.
  situacao?: string;
  // Variant of lab-carga/montagem.json applied over the parts, with the project's
  // description (an assumption of the project, not checked by the lab).
  variante?: string;
  variante_descricao?: string;
}

export interface ResolvedRunParams extends RunParams {
  nome_banco: string;
  nome_redis: string;
}

export interface ResourceUsage {
  servico: string;
  cpu_med: number;
  cpu_max: number;
  limite_cpu: number;
  mem_max: number;
  limite_mem: number;
}

export interface NameCount {
  nome: string;
  n: number;
}

export interface EndpointReport {
  nome: string;
  req: number;
  erros: number;
  erros_pct: number;
  p50: number;
  p95: number;
  p99: number;
  max: number;
  status: Level;
  codigos?: NameCount[];
  // Requisições que os percentis usaram, quando menos que `req` (só as do regime).
  amostras?: number;
}

export interface RoundSummary {
  requisicoes: number;
  req_s: number;
  p50: number;
  p95: number;
  p95_conexao: number;
  max: number;
  erros_pct: number;
  checks_pct: number;
  tem_checks: boolean;
  status: Level;
  status_p95: Level;
  status_erros: Level;
  status_checks: Level;
  recursos: ResourceUsage[] | null;
  lentos?: EndpointReport[];
  oom?: boolean;
  sem_atendimento?: number;
  fases?: PhaseReport[];
  recuperou?: boolean;
}

export interface GroupReport {
  nome: string;
  prefixo: string;
  meta_ms: number;
  requisicoes: number;
  amostras?: number;
  p95: number;
  status: Level;
}

// Janela em que tempos e req/s foram medidos: depois da rampa e dentro da duração.
export interface SteadyReport {
  rampa_s: number;
  duracao_s: number;
  amostras: number;
}

export interface PhaseReport {
  fase: 'antes' | 'sobrecarga' | 'recuperacao';
  requisicoes: number;
  p95: number;
  erros_pct: number;
  sem_atendimento: number;
}

export interface Stage {
  nome: string;
  status: 'pendente' | 'rodando' | 'ok' | 'erro';
  inicio?: string;
  fim?: string;
  estimativa_s?: number;
  resumo?: string;
  rodada?: RoundSummary;
}

export interface Verdict {
  nivel: Level;
  titulo: string;
  resumo: string;
}

export interface ProgressBar {
  feito: number;
  total: number;
  inicio: number;
  est: number;
}

export interface SavedRun {
  id: string;
  envio: string;
  projeto: string;
  solicitante: string;
  usuario_id?: number | null;
  banco: string;
  parametros: RunParams;
  status: RunStatus;
  erro?: string;
  etapas: Stage[] | null;
  ambiente?: Record<string, string>;
  limites?: Record<string, [number, number]>;
  branch?: string;
  commit?: string;
  veredito?: Verdict;
  criada_em: string;
  iniciada_em?: string;
  terminada_em?: string;
  repeticao?: RepeatSeries;
}

export interface StopRule {
  max_ms?: number;
  erro_fatal?: boolean;
  erros?: boolean;
  presos?: boolean;
}

// Series that repeats the same test until the condition shows up in a report.
export interface RepeatSeries {
  primeira: string;
  tentativa: number;
  maximo: number;
  ate: StopRule;
  reproduziu?: boolean;
  motivo?: string;
  proxima?: string;
}

export interface Run extends Omit<SavedRun, 'parametros'> {
  parametros: ResolvedRunParams;
  ativa: boolean;
  barra: ProgressBar;
}

export interface Finding {
  nivel: Level;
  titulo: string;
  detalhe: string;
  sugestao?: string;
}

export interface QueryGroup {
  consulta: string;
  total_s: number;
  execucoes: number;
  linhas: number;
}

export interface FpmReport {
  processos: number;
  ativos_max: number;
  fila_max: number;
  esgotou: number;
  // Bytes: largest peak memory of a single request seen in FPM status samples.
  memoria_req_max?: number;
  // Bytes: max over samples of the sum of every process's last-request memory.
  memoria_soma_max?: number;
}

// EXPLAIN ANALYZE of a slow SELECT pattern, run after the round on the idle database.
export interface QueryPlan {
  consulta: string;
  plano?: string;
  erro?: string;
}

// Per Laravel route, reported by the lab's provider installed in the app.
export interface AppRoute {
  rota: string;
  req: number;
  consultas_med: number;
  consultas_max: number;
  consultas_ms_med: number;
  memoria_med: number;
  memoria_max: number;
  // Only from a provider that records CPU and time inside PHP; absent in older ones.
  cpu_ms_med?: number;
  cpu_ms_max?: number;
  cpu_s_total?: number;
  duracao_ms_med?: number;
}

export interface LevelReport {
  vus: number;
  base: string;
  requisicoes: number;
  req_s: number;
  duracao_s: number;
  iteracoes_s: number;
  erros_pct: number;
  checks_pct: number;
  tem_checks: boolean;
  p50: number;
  p95: number;
  p99: number;
  p95_conexao: number;
  max: number;
  status_p95: Level;
  status_erros: Level;
  status_checks: Level;
  status: Level;
  endpoints: EndpointReport[] | null;
  checks_falhos?: NameCount[];
  recursos: ResourceUsage[] | null;
  fpm?: FpmReport;
  queries?: QueryGroup[];
  queries_total: number;
  planos?: QueryPlan[];
  rotas_app?: AppRoute[];
  filas?: NameCount[];
  jobs_falhos: number;
  tem_filas: boolean;
  oom: boolean;
  reinicios: number;
  gerador_pct: number;
  tem_html: boolean;
  iteracoes?: number;
  sem_atendimento?: number;
  status_max?: Level;
  p95_demais?: number;
  grupos?: GroupReport[];
  fases?: PhaseReport[];
  recuperou?: boolean;
  regime?: SteadyReport;
  php?: PhpReport;
  banco_esperas?: DbWaitReport;
  php_presos?: StuckReport;
  sessoes?: SessionUse[];
  coleta?: Record<string, { estado: 'ok' | 'indisponivel' | 'erro'; motivo?: string }>;
  max_total?: number;
}

// Stack of slow requests that stopped at the same point of the application.
export interface SlowStack {
  requisicao: string;
  origem: 'aplicacao' | 'php-fpm';
  registros: number;
  processos: number;
  segundos_max: number;
  cpu_ms?: number;
  trechos_app?: string[];
  pilha: string[];
  ciclo?: number;
  ciclo_trechos?: string[];
}

export interface PhpReport {
  fatais?: NameCount[];
  encerrados?: NameCount[];
  lentas?: SlowStack[];
}

export interface DbWaitReport {
  amostras: number;
  lock: number;
  longas: number;
  ociosas_em_transacao: number;
  consulta_s_max: number;
  consultas?: NameCount[];
  log?: NameCount[];
}

export interface StuckReport {
  processos: number;
  segundos_max: number;
  sem_cpu: number;
  estados: NameCount[];
  requisicoes?: NameCount[];
}

export interface SessionUse {
  cenario: string;
  iteracoes: number;
  logins: number;
  logouts: number;
}

export interface ScenarioReport {
  nome: string;
  capacidade: number;
  niveis: LevelReport[] | null;
}

export interface Report {
  incompleto?: boolean;
  falhas_coleta?: string[];
  gerado_em: string;
  metas: Targets;
  banco: string;
  limite_lenta_s?: number;
  perfil?: string;
  situacao?: string;
  veredito: Verdict;
  achados: Finding[] | null;
  cenarios: ScenarioReport[] | null;
  filas_com_worker: string[] | null;
}

export interface LogLine {
  tipo: 'secao' | 'passo' | 'aviso' | 'erro' | 'ok' | 'ruido' | 'texto';
  hora?: string;
  fonte?: string;
  texto: string;
}

export interface LogRecord {
  linhas: LogLine[] | null;
  omitido: number;
  pos: number;
  completo: string;
}

export interface RunPage {
  execucao: Run;
  relatorio: Report | null;
  outras: Run[];
  posicao: number;
  log: LogRecord;
  log_app?: LogRecord;
}

export interface StateEvent {
  execucao: Run;
  posicao: number;
}

export interface LogEvent {
  linhas: LogLine[] | null;
  cortado: boolean;
}

export interface CompareEndpointLevel {
  vus: number;
  versoes: (number | null)[];
  ruido: number;
  ruido_medido: boolean;
}

export interface CompareEndpoint {
  nome: string;
  niveis: CompareEndpointLevel[] | null;
}

export interface CompareRow {
  vus: number;
  versoes: (LevelReport | null)[];
  ruido: number;
  ruido_medido: boolean;
}

export interface CompareScenario {
  nome: string;
  linhas: CompareRow[] | null;
  endpoints: CompareEndpoint[] | null;
}

export interface Comparison {
  execucoes: SavedRun[];
  relatorios: Report[];
  cenarios: CompareScenario[] | null;
}

export interface ComparePage {
  comparacao: Comparison;
  diferencas: (string[] | null)[];
}

export interface ProjectVar {
  nome: string;
  padrao: string;
  tem_padrao: boolean;
  onde: string;
}

export interface ComposeService {
  nome: string;
  imagem?: string;
  build?: boolean;
  portas?: number[];
  papel?: string;
  comando?: string;
}

export interface ComposeInfo {
  arquivo: string;
  servicos: ComposeService[] | null;
  entrada: string;
  porta_entrada: number;
  artisan: string;
  banco?: string;
  banco_imagem?: string;
  redis?: string;
  redis_imagem?: string;
  erro?: string;
  avisos?: string[];
}

export interface Detection {
  laravel: string;
  php_requisito: string;
  php_sugerido: string;
  frontend: boolean;
  dockerfile: boolean;
  apache?: boolean;
  porta_docker: number;
  seeders: string[] | null;
  cenarios: string[] | null;
  banco_exemplo: string;
  redis: boolean;
  avisos: string[] | null;
  variaveis: ProjectVar[] | null;
  workers: QueueWorker[] | null;
  agendador: boolean;
  compose?: ComposeInfo;
  montagem?: unknown;
  variantes?: { nome: string; descricao: string; origem?: string; montagem?: unknown }[];
}

export interface Upload {
  id: string;
  projeto: string;
  solicitante: string;
  banco: string;
  arquivo: string;
  tamanho: number;
  hash: string;
  criado_em: string;
  deteccao: Detection;
  repositorio?: string;
  commit?: string;
  mensagem?: string;
}

export interface Project {
  id: string;
  nome: string;
  repo: string;
  branch_padrao: string;
  acompanhar: string[];
  banco: string;
  solicitante: string;
  criado_em: string;
  intervalo_min: number;
  rodar_ao_atualizar: boolean;
  segredo: string;
  dono_id?: number;
  membros?: number[];
  detectar_banco?: boolean;
  /** Only in the project list: the current user is a member. */
  meu?: boolean;
  montagem?: ResolvedRunParams;
  commit?: string;
  mensagem?: string;
  envio?: string;
  verificado_em?: string;
  atualizado_em?: string;
  erro?: string;
}

export interface ProjectForm {
  nome: string;
  repo: string;
  branch_padrao: string;
  acompanhar: string[];
  banco: string;
  intervalo_min: number;
  rodar_ao_atualizar: boolean;
}

export interface RepoBranch {
  nome: string;
  commit: string;
  mensagem: string;
  autor: string;
  data: string;
  pronto: boolean;
  verificada: boolean;
}

export interface RefCheck {
  commit: string;
  mensagem: string;
  autor: string;
  data: string;
  cenarios: string[] | null;
  montagem: boolean;
  seeder: boolean;
  pronto: boolean;
}

export interface NewRunPage {
  limite_mb: number;
  prompt: string;
}

export interface ImageOption {
  motor: string;
  imagem: string;
  nome: string;
}

export interface ConfigOptions {
  imagens_banco: ImageOption[];
  imagens_redis: ImageOption[];
  motores: Record<string, string>;
  duracoes: string[];
  cpus: string[];
  memorias: string[];
  memorias_pequenas: string[];
  versoes_php: string[];
  rampas: number[];
}

export interface ConfigurePage {
  envio: Upload;
  projeto?: Project;
  parametros: ResolvedRunParams;
  // What the project asks for: compose/Dockerfile detection + lab-carga/montagem.json.
  padrao_projeto?: ResolvedRunParams;
  opcoes: ConfigOptions;
  // Each variant of lab-carga/montagem.json resolved over padrao_projeto.
  variantes?: Record<string, ResolvedRunParams>;
}

export interface RunRequest {
  parametros: RunParams;
  salvar_montagem: boolean;
  branch?: string;
}

export interface ProjectsPage {
  projetos: Project[] | null;
  sincronizando: string;
}

export interface ProjectMember {
  id: number;
  nome: string;
  login: string;
}

export interface ProjectPage {
  projeto: Project;
  execucoes: Run[];
  envio: Upload | null;
  motores: Record<string, string>;
  sincronizando: boolean;
  /** Empty for those who cannot edit the project (the URL carries the token). */
  gancho: string;
  dono: ProjectMember | null;
  membros: ProjectMember[];
  membro: boolean;
  pode_editar: boolean;
  pode_gerenciar_membros: boolean;
  pode_remover: boolean;
}

/** HTTP 409 body when the repository already belongs to a project. */
export interface DuplicateProject {
  erro: string;
  projeto: string;
  nome: string;
  membro: boolean;
}

export interface DiagnosticCheck {
  nome: string;
  estado: 'ok' | 'aviso' | 'falha';
  obrigatorio: boolean;
  detalhe: string;
  dica?: string;
}

export interface Diagnostics {
  ok: boolean;
  verificacoes: DiagnosticCheck[];
}
