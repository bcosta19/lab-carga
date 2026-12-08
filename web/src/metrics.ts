export type MetricId =
  | 'veredito' | 'usuarios' | 'pessoas_min' | 'perfil' | 'situacao' | 'rampa' | 'aquecimento'
  | 'p50' | 'p95' | 'p99' | 'maximo' | 'conexao'
  | 'vazao' | 'requisicoes' | 'erros' | 'verificacoes' | 'sem_atendimento' | 'capacidade'
  | 'cpu' | 'memoria' | 'oom' | 'processos_php' | 'memoria_php'
  | 'consultas' | 'consultas_por_req' | 'linhas_lidas' | 'planos' | 'rotas_app'
  | 'jobs_pendentes' | 'jobs_falhos' | 'gerador';

export interface MetricEntry {
  id: MetricId;
  name: string;
  group: string;
  short: string;
  measures: string;
  howToRead: string;
  good: string;
  concerning: string;
  whatToDo: string;
}

type MetricContent = Omit<MetricEntry, 'id' | 'group'>;

const GROUP_DECISION = 'Como o resultado é decidido';
const GROUP_LATENCY = 'Tempo de resposta';
const GROUP_THROUGHPUT = 'Volume e falhas';
const GROUP_RESOURCES = 'Recursos do ambiente';
const GROUP_DATABASE = 'Banco de dados';
const GROUP_QUEUES = 'Filas';

export const metricGroups: { name: string; ids: MetricId[] }[] = [
  { name: GROUP_DECISION, ids: ['veredito', 'capacidade', 'usuarios', 'pessoas_min', 'perfil', 'situacao', 'rampa', 'aquecimento'] },
  { name: GROUP_LATENCY, ids: ['p50', 'p95', 'p99', 'maximo', 'conexao'] },
  { name: GROUP_THROUGHPUT, ids: ['vazao', 'requisicoes', 'erros', 'verificacoes', 'sem_atendimento'] },
  { name: GROUP_RESOURCES, ids: ['cpu', 'memoria', 'oom', 'processos_php', 'memoria_php', 'gerador'] },
  { name: GROUP_DATABASE, ids: ['consultas', 'consultas_por_req', 'linhas_lidas', 'planos', 'rotas_app'] },
  { name: GROUP_QUEUES, ids: ['jobs_pendentes', 'jobs_falhos'] },
];

const entries: Record<MetricId, MetricContent> = {
  veredito: {
    name: 'Veredito',
    short: 'Resumo do teste: até quantos usuários simultâneos a aplicação atende às metas.',
    measures: 'Junta o resultado de todos os cenários. O cenário com menor capacidade decide o veredito.',
    howToRead: 'Verde: atendeu às metas em todos os níveis. Amarelo: atende até N usuários. Vermelho: falhou já no primeiro nível ou a coleta ficou incompleta.',
    good: 'Atender às metas no maior nível testado.',
    concerning: 'Falhar no primeiro nível, ou "Coleta incompleta": nesse caso nenhum nível foi validado.',
    whatToDo: 'Leia os pontos de atenção logo abaixo; eles dizem o que falhou e por onde começar.',
  },
  capacidade: {
    name: 'Capacidade',
    short: 'Maior número de usuários simultâneos em que todas as metas foram cumpridas.',
    measures: 'Percorre os níveis em ordem e para no primeiro que não ficou dentro da meta em p95, erros e verificações.',
    howToRead: 'Um nível em atenção já interrompe a contagem, mesmo que os seguintes passem. 0 significa que nenhum nível atendeu.',
    good: 'Capacidade igual ao maior nível testado, com folga de CPU e memória.',
    concerning: 'Capacidade abaixo do número de usuários esperado em produção.',
    whatToDo: 'Veja qual meta falhou no primeiro nível fora da meta e os recursos naquele nível.',
  },
  usuarios: {
    name: 'Usuários simultâneos',
    short: 'Quantos usuários virtuais do k6 executam o cenário ao mesmo tempo em cada rodada (nível).',
    measures: 'Cada usuário repete o cenário em laço durante a rodada. Cada nível é uma rodada separada, com o banco restaurado.',
    howToRead: 'Não é o mesmo que usuários cadastrados nem acessos por dia: são pessoas usando o sistema exatamente ao mesmo tempo.',
    good: 'Níveis que cubram o pico real esperado, com um nível acima para ver a folga.',
    concerning: 'Testar só níveis baixos: o gargalo pode aparecer logo acima.',
    whatToDo: 'Ajuste os níveis na tela de configuração (padrão: 1, 5, 10 e 20).',
  },
  pessoas_min: {
    name: 'Pessoas por minuto',
    short: 'Quantas pessoas chegam a cada minuto; cada uma faz a jornada inteira do cenário (modelo aberto).',
    measures: 'No perfil "Pessoas por minuto", o k6 começa uma jornada nova no ritmo do nível, mesmo que as anteriores ainda não tenham terminado. Os cenários rodam juntos e o ritmo é dividido pelos pesos (ao menos 1 por minuto em cada).',
    howToRead: 'É a medida da procura: 44 mil pessoas na pior hora são ~733 por minuto. Com usuários simultâneos, um sistema lento recebe menos pedidos; aqui as pessoas continuam chegando e se acumulam, como na vida real.',
    good: 'O nível da pior hora estimada atendido com tempo bom, com folga.',
    concerning: 'Pessoas sem atendimento ou tempo crescendo de um nível para o outro.',
    whatToDo: 'Estime a pior hora (ex.: 10% do total do período) e teste do normal até acima dela.',
  },
  perfil: {
    name: 'Perfil de carga',
    short: 'Como os níveis viram rodadas: escada (cada cenário sozinho), misto (todos juntos), pessoas por minuto (chegadas), pico (surto no meio da rodada) ou resistência (um nível longo).',
    measures: 'Escada: cada cenário roda sozinho, um nível por rodada. Misto: todos os cenários rodam ao mesmo tempo em cada nível, com os usuários divididos pelos pesos; o relatório mostra uma linha "misto" por nível e os endpoints de todos os fluxos. Pessoas por minuto: o nível é o ritmo de chegada, cada pessoa faz a jornada inteira e todos os cenários rodam juntos; o relatório mostra uma linha "chegadas" por nível. Pico: cada rodada fica em 20% do nível por um terço do tempo, salta para o nível em 10 s, segura um terço e volta para 20%. Resistência: um único nível por 15 a 60 minutos.',
    howToRead: 'Escada mede a capacidade de cada fluxo isolado; misto mostra a disputa por CPU, banco e cache entre fluxos, mais perto da produção. Pessoas por minuto responde quantas pessoas a produção atende com tempo bom. No pico, o p95 e os erros incluem o surto e a recuperação. Na resistência, compare o começo e o fim: memória e tempo de resposta não deveriam subir.',
    good: 'Capacidade parecida entre escada e misto; em pessoas por minuto, a pior hora estimada atendida com folga; no pico, erros só durante o salto; na resistência, memória estável.',
    concerning: 'Misto bem abaixo da escada (fluxos brigando pelo mesmo recurso), pessoas sem atendimento, erros que continuam depois do pico ou memória que só cresce na resistência.',
    whatToDo: 'Comece pela escada para achar o gargalo de cada fluxo; depois use pessoas por minuto para dimensionar a produção, o pico para eventos e a resistência antes de grandes lançamentos.',
  },
  situacao: {
    name: 'Situação',
    short: 'No perfil pessoas por minuto, como o ritmo de chegada se comporta: normal, abertura, sobrecarga (2×) ou uma hora seguida.',
    measures: 'Normal: entrada gradual e o ritmo do nível pela rodada toda. Abertura: 20% do ritmo por um terço da rodada e salto para o nível em 10 s. Sobrecarga: um terço no nível, um terço com o dobro, um terço de volta ao nível, cada fase medida à parte. Uma hora seguida: um nível por 60 minutos.',
    howToRead: 'Na sobrecarga, o nível passa se a fase antes ficou nas metas e a fase depois voltou ao normal (p95 até 1,5× o de antes ou dentro da meta, erros não acima dos de antes ou da meta, ninguém sem atendimento). A fase com o dobro é informativa.',
    good: 'Abertura sem pessoas sem atendimento; depois da sobrecarga, tudo de volta ao normal.',
    concerning: 'Sistema que continua lento ou com erros depois da sobrecarga: filas, conexões ou processos presos.',
    whatToDo: 'Simule as situações reais do projeto: abertura de inscrições, último dia, dia do resultado, uma hora de pico.',
  },
  rampa: {
    name: 'Entrada gradual',
    short: 'Segundos em que os usuários vão entrando aos poucos antes de a carga ficar constante.',
    measures: 'Durante a entrada gradual o número de usuários sobe até o nível; depois fica constante pela duração da rodada. Vai de 0 a 60 s no painel (padrão 10 s).',
    howToRead: 'Com 0, todos entram juntos, o que gera um pico artificial no início. Nos perfis de carga constante, tempos de resposta e req/s são medidos só depois da entrada gradual e antes do fim da duração (em regime).',
    good: 'Alguns segundos de entrada, curtos perto da duração da rodada.',
    concerning: 'Entrada longa demais em rodada curta: boa parte do tempo fica com menos usuários que o nível.',
    whatToDo: 'Mantenha o padrão, a menos que queira simular um pico súbito (0 s).',
  },
  aquecimento: {
    name: 'Aquecimento',
    short: 'Se cada nível é medido logo após restaurar o banco (frio) ou depois de 15 s de aquecimento (quente).',
    measures: 'Frio: só há um aquecimento inicial de 15 s, descartado, antes do primeiro nível. Quente: antes de cada nível roda 15 s com até 2 usuários, fora da medição.',
    howToRead: 'Frio mostra o pior caso (caches e banco vazios após a restauração). Quente aproxima um servidor que já está em uso.',
    good: 'Comparar só execuções com o mesmo aquecimento.',
    concerning: 'Diferença grande entre frio e quente: a aplicação depende muito de cache.',
    whatToDo: 'Escolha em "Medir sem aquecer" ou "Aquecer antes de medir"; dá para usar um cenário de leitura só para aquecer.',
  },
  p50: {
    name: 'p50 (mediana)',
    short: 'Metade das requisições respondeu em até este tempo. É o tempo "típico".',
    measures: 'O tempo de resposta que divide as requisições ao meio: 50% foram mais rápidas, 50% mais lentas. Nos perfis de carga constante, só contam as requisições em regime, sem a entrada gradual nem o encerramento.',
    howToRead: 'Compare com o p95: se o p95 for muito maior, poucas requisições estão bem lentas.',
    good: 'Baixo e estável entre os níveis.',
    concerning: 'p50 já alto com 1 usuário: o próprio código é lento, não a carga.',
    whatToDo: 'Procure consultas lentas e N+1 nas telas do cenário.',
  },
  p95: {
    name: 'p95',
    short: '95% das requisições responderam em até este tempo. É a meta principal de tempo (padrão 500 ms).',
    measures: 'O tempo abaixo do qual ficam 95% das requisições; só 1 em 20 foi mais lenta.',
    howToRead: 'Até a meta: ok. Até 2× a meta: atenção. Acima de 2×: abaixo da meta.',
    good: 'Dentro da meta em todos os níveis, crescendo pouco com mais usuários.',
    concerning: 'Subir muito de um nível para outro: algum recurso chegou ao limite.',
    whatToDo: 'Lentidão que cresce com usuários costuma ser CPU ou banco; lentidão já com 1 usuário é o código (consultas, N+1).',
  },
  p99: {
    name: 'p99',
    short: '99% das requisições responderam em até este tempo: mostra os casos mais lentos.',
    measures: 'O tempo abaixo do qual ficam 99% das requisições; 1 em 100 foi mais lenta.',
    howToRead: 'Não entra na meta. Ajuda a ver se os casos ruins são raros ou frequentes.',
    good: 'Próximo do p95.',
    concerning: 'Muito acima do p95: picos ocasionais (fila de processos, consultas pesadas, travas).',
    whatToDo: 'Veja quais telas têm p95 alto e o uso dos processos PHP-FPM.',
  },
  sem_atendimento: {
    name: 'Pessoas sem atendimento',
    short: 'Pessoas que chegaram e nem começaram a jornada: o gerador não tinha usuário livre porque as jornadas em andamento demoraram demais.',
    measures: 'É o dropped_iterations do k6 no perfil pessoas por minuto. Cada fluxo tem até 1.000 usuários virtuais, o bastante para jornadas de até 5 minutos no ritmo do nível.',
    howToRead: 'Qualquer valor acima de zero reprova o nível: em produção são pessoas esperando ou desistindo.',
    good: 'Zero em todos os níveis.',
    concerning: 'Qualquer pessoa sem atendimento, principalmente já em níveis baixos.',
    whatToDo: 'Veja os endpoints mais lentos e os recursos do nível: CPU no limite ou processos PHP esgotados seguram as jornadas.',
  },
  maximo: {
    name: 'Máximo',
    short: 'A requisição mais lenta da rodada.',
    measures: 'O maior tempo de resposta medido no nível.',
    howToRead: 'Um único valor isolado; pode ser um caso pontual. Não entra na meta.',
    good: 'Na mesma ordem de grandeza do p99.',
    concerning: 'Muito acima do p99: alguma requisição travou ou esperou demais.',
    whatToDo: 'Se coincidir com erros "sem resposta", o servidor não deu conta da carga.',
  },
  conexao: {
    name: 'Espera pela conexão (p95)',
    short: 'Tempo para conseguir a conexão (DNS, TCP, TLS e fila do servidor para aceitar), fora do tempo de resposta.',
    measures: 'O p95 do tempo antes de enviar a requisição. O tempo de resposta não inclui essa espera.',
    howToRead: 'Sem KeepAlive, cada requisição abre uma conexão nova; uma espera alta indica o servidor demorando para aceitar.',
    good: 'Poucos milissegundos.',
    concerning: 'Crescer com o número de usuários: o servidor web está com fila para aceitar conexões.',
    whatToDo: 'Some essa espera ao p95 para ter o tempo sentido pelo usuário; veja processos PHP-FPM e CPU.',
  },
  vazao: {
    name: 'Vazão (req/s)',
    short: 'Requisições atendidas por segundo, em média, durante a rodada.',
    measures: 'Requisições que começaram na carga constante (depois da entrada gradual, antes do fim da duração) divididas pela duração. Nos perfis pico e pessoas por minuto: total de requisições dividido pelo tempo da rodada.',
    howToRead: 'Deve crescer junto com os usuários. Quando para de crescer e o p95 sobe, o ambiente chegou na capacidade máxima.',
    good: 'Crescer de forma proporcional aos usuários.',
    concerning: 'Usuários 1,5× maiores e vazão menos de 15% maior, com p95 subindo mais de 1,5×: o relatório marca a vazão máxima.',
    whatToDo: 'Veja qual recurso está no limite (CPU, PHP-FPM, banco) no nível em que a vazão parou.',
  },
  requisicoes: {
    name: 'Requisições',
    short: 'Total de requisições HTTP feitas pelo k6 no nível medido.',
    measures: 'Cada página, envio de formulário ou chamada de API do cenário conta uma requisição. O aquecimento não entra.',
    howToRead: 'Base de todas as porcentagens. Poucas requisições tornam p95 e erros menos confiáveis.',
    good: 'Centenas ou mais por nível.',
    concerning: 'Poucas dezenas: a rodada é curta demais para conclusões.',
    whatToDo: 'Aumente a duração da rodada se o número for baixo.',
  },
  erros: {
    name: 'Erros',
    short: 'Porcentagem de respostas com erro: HTTP 4xx/5xx ou sem resposta. Meta padrão: até 1%.',
    measures: 'Requisições que o k6 não considerou bem-sucedidas, por tela e por código HTTP.',
    howToRead: 'Até a meta: ok. Até 5× a meta (no mínimo 5%): atenção. Acima disso: abaixo da meta.',
    good: '0%.',
    concerning: '"Sem resposta" (tempo esgotado ou conexão recusada), 5xx ou 419 (sessão/CSRF) aparecendo com mais usuários.',
    whatToDo: 'Veja os códigos por tela nos pontos de atenção e o log da aplicação no fim da página.',
  },
  verificacoes: {
    name: 'Verificações',
    short: 'Porcentagem de checks do cenário que passaram, como "login entrou". Meta padrão: ao menos 99%.',
    measures: 'Os check() do k6. As funções do lab.js (abrir, enviar, entrar) já verificam o status e se o login de fato entrou.',
    howToRead: 'Na meta: ok. Até 5 pontos abaixo: atenção. Mais de 5 pontos abaixo: abaixo da meta.',
    good: '100%.',
    concerning: 'Falhas com HTTP 200: o fluxo quebrou (ex.: voltou para a tela de login) sem gerar erro HTTP.',
    whatToDo: 'Veja quais verificações falharam; se o cenário não tem nenhuma, só os erros HTTP são avaliados.',
  },
  cpu: {
    name: 'CPU',
    short: 'Uso médio de CPU do container em relação ao limite dado a ele.',
    measures: 'Média de uso durante a rodada, em % do limite de núcleos do container (aplicação, banco, etc.).',
    howToRead: 'O relatório aponta quando a média chega a 85% do limite na aplicação ou no banco.',
    good: 'Abaixo de 85%, com folga para picos.',
    concerning: 'Aplicação no limite: gargalo de processamento PHP. Banco no limite: consultas pesadas.',
    whatToDo: 'Na aplicação, leve trabalho repetido para cache e confira o OPcache; no banco, veja as consultas e índices.',
  },
  memoria: {
    name: 'Memória',
    short: 'Pico de memória do container em relação ao limite dado a ele.',
    measures: 'O maior uso de memória da rodada, em % do limite do container.',
    howToRead: 'O relatório aponta quando o pico chega a 90% do limite na aplicação ou no banco.',
    good: 'Pico bem abaixo de 90%.',
    concerning: 'Perto do limite o container pode ser morto por falta de memória (OOM).',
    whatToDo: 'Reduza o consumo por requisição (coleções grandes em memória) ou o número de processos PHP-FPM.',
  },
  oom: {
    name: 'Queda por falta de memória',
    short: 'Se a aplicação foi morta por falta de memória (OOM) ou reiniciou durante a rodada.',
    measures: 'O estado do container: morto pelo sistema por exceder a memória e quantas vezes reiniciou.',
    howToRead: 'Qualquer ocorrência é crítica: requisições em andamento se perdem.',
    good: 'Nenhuma queda nem reinício.',
    concerning: 'Qualquer queda.',
    whatToDo: 'Veja o log da aplicação. Com muitos usuários, use menos processos PHP-FPM ou mais memória.',
  },
  processos_php: {
    name: 'Processos PHP',
    short: 'Processos PHP-FPM ocupados e requisições esperando na fila por um processo livre.',
    measures: 'Quantos processos ficaram ativos no máximo, o total configurado e o tamanho máximo da fila.',
    howToRead: 'Todos ocupados com fila, ou o limite de processos atingido, significa requisições esperando.',
    good: 'Sempre algum processo livre e fila zero.',
    concerning: 'Processos esgotados: o tempo de resposta inclui espera na fila.',
    whatToDo: 'Se a CPU tem folga (abaixo de 75%), aumente pm.max_children; se não, reduza o custo de cada requisição ou dê mais CPU.',
  },
  memoria_php: {
    name: 'Memória do PHP por requisição',
    short: 'Maior memória usada por uma única requisição e a soma estimada de todos os processos PHP-FPM ao mesmo tempo.',
    measures: 'O pico de memória da última requisição de cada processo, lido do status do PHP-FPM durante a rodada. A soma junta todos os processos de uma mesma amostra.',
    howToRead: 'A soma perto do limite de memória da aplicação indica risco de OOM ao aumentar processos. Uma requisição muito acima das demais costuma carregar dados demais.',
    good: 'Poucas dezenas de MB por requisição e soma bem abaixo do limite do container.',
    concerning: 'Requisições de centenas de MB, ou soma perto do limite de memória.',
    whatToDo: 'Pagine ou use chunk/cursor em listagens e exportações; só aumente pm.max_children se a soma couber na memória.',
  },
  gerador: {
    name: 'Gerador de carga',
    short: 'Uso de CPU do k6, que simula os usuários. Se ele sobrecarrega, os tempos medidos ficam inflados.',
    measures: 'Uso médio dos núcleos reservados ao k6 durante a rodada.',
    howToRead: 'O relatório aponta a partir de 80%: os tempos podem refletir o gerador, não a aplicação.',
    good: 'Abaixo de 80%.',
    concerning: 'A partir de 80%: os resultados daquele nível são pouco confiáveis.',
    whatToDo: 'Reduza o número de usuários ou reserve mais núcleos para o k6 (cpus_gerador no lab.json).',
  },
  consultas: {
    name: 'Consultas',
    short: 'Consultas SQL que mais somaram tempo no banco no nível mais alto.',
    measures: 'Execuções, tempo médio e total de cada consulta (slow log do MySQL ou pg_stat_statements).',
    howToRead: 'Olhe primeiro as que mais somam tempo. O relatório aponta média de 100 ms ou mais como consulta lenta.',
    good: 'Médias de poucos milissegundos.',
    concerning: 'Média de 100 ms ou mais, ou uma consulta rápida executada milhares de vezes.',
    whatToDo: 'Rode EXPLAIN na consulta; costuma faltar índice ou ela traz dados demais.',
  },
  consultas_por_req: {
    name: 'Consultas por requisição',
    short: 'Média de consultas SQL por requisição HTTP. Muitas indicam N+1.',
    measures: 'Total de consultas no banco dividido pelo total de requisições do nível mais alto.',
    howToRead: 'O relatório aponta a partir de 30 em média: sinal típico de relacionamento carregado dentro de um laço.',
    good: 'Poucas, e estáveis.',
    concerning: '30 ou mais em média.',
    whatToDo: 'Use eager loading (with()) nas listagens; confira com Laravel Debugbar ou Model::preventLazyLoading().',
  },
  linhas_lidas: {
    name: 'Linhas lidas',
    short: 'Linhas que o banco examinou por execução da consulta. Muitas indicam índice faltando.',
    measures: 'Média de linhas examinadas por execução (só MySQL/MariaDB, pelo slow log).',
    howToRead: 'O relatório aponta a partir de 10 mil linhas por execução.',
    good: 'Perto do número de linhas que a consulta devolve.',
    concerning: '10 mil ou mais: fica mais lenta conforme os dados crescem em produção.',
    whatToDo: 'Crie índice nas colunas do WHERE e do ORDER BY.',
  },
  planos: {
    name: 'Planos de execução',
    short: 'EXPLAIN ANALYZE das consultas mais lentas, rodado após a rodada com o banco ocioso.',
    measures: 'Como o banco executa cada padrão de consulta (índices usados, linhas lidas, tempo), dentro de uma transação somente leitura.',
    howToRead: 'Varredura completa (Seq Scan, type ALL) em tabela grande indica índice faltando. Plano rápido aqui com requisições lentas na carga indica fila ou saturação, não a consulta em si.',
    good: 'Uso de índices e poucas linhas lidas.',
    concerning: 'Varreduras completas, ordenação em disco ou muitas linhas lidas para poucas devolvidas.',
    whatToDo: 'Crie índices para o WHERE e o ORDER BY, ou reescreva a consulta para trazer menos dados.',
  },
  rotas_app: {
    name: 'Consultas e memória por rota',
    short: 'Consultas ao banco, tempo no banco, memória, CPU e tempo dentro do PHP de cada rota, medidos pela própria aplicação.',
    measures: 'Média e máximo por requisição de cada rota do Laravel, registrados pelo LabCargaServiceProvider durante a medição: consultas, memória, tempo de CPU (usuário + sistema) e tempo total dentro do PHP.',
    howToRead: 'Rota com muitas consultas por requisição costuma ter N+1; tempo no banco perto do tempo de resposta indica gargalo no banco. Tempo no PHP alto com CPU baixa é espera (banco, trava, E/S ou limite de CPU do container); CPU alta é o código da própria rota.',
    good: 'Poucas consultas e memória estável por requisição.',
    concerning: 'Dezenas de consultas por requisição, ou memória máxima muito acima da média.',
    whatToDo: 'Use eager loading (with()) e pagine. Sem dados: instale o LabCargaServiceProvider na aplicação (instruções no diagnóstico copiado).',
  },
  jobs_pendentes: {
    name: 'Jobs pendentes',
    short: 'Jobs que ficaram nas filas ao fim da rodada, sem serem processados.',
    measures: 'Quantos jobs restavam em cada fila no fim de cada nível.',
    howToRead: 'Jobs acumulados no maior nível: os workers não acompanharam. Jobs numa fila sem worker nunca serão processados (crítico).',
    good: 'Zero ao fim da rodada.',
    concerning: 'Acúmulo: em produção vira atraso (e-mails e PDFs demorando).',
    whatToDo: 'Aumente os workers da fila, dê mais CPU a eles ou reduza o custo de cada job; inclua filas sem worker no campo Workers.',
  },
  jobs_falhos: {
    name: 'Jobs com falha',
    short: 'Jobs que falharam e foram para a tabela failed_jobs.',
    measures: 'Quantos jobs terminaram com erro durante o nível.',
    howToRead: 'Qualquer falha é apontada a partir do primeiro nível em que aparece.',
    good: 'Zero.',
    concerning: 'Falhas que só surgem com mais usuários (tempo esgotado, concorrência).',
    whatToDo: 'Veja o log da aplicação e dos workers no fim da página.',
  },
};

export const metricsCatalog = Object.fromEntries(
  metricGroups.flatMap((g) => g.ids.map((id) => [id, { id, group: g.name, ...entries[id] }])),
) as Record<MetricId, MetricEntry>;
