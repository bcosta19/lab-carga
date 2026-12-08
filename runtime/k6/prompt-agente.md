Prepare este projeto Laravel para um teste de carga no Lab de carga da equipe. Crie os arquivos direto no repositório, numa branch que eu possa enviar ao laboratório.

## Como o laboratório funciona

O laboratório lê uma branch do repositório e sobe um ambiente de produção, seguindo o `compose.yaml` ou o `Dockerfile` do projeto quando existem (ou nginx + PHP-FPM + MySQL/PostgreSQL), com `APP_ENV=production`. Depois roda `php artisan migrate --force` e o seeder escolhido, e executa os cenários k6 com vários níveis de usuários simultâneos: cada fluxo sozinho, todos ao mesmo tempo (tráfego misto) ou em pico repentino. Ele mede tempo de resposta por endpoint, erros, CPU, memória e as queries do banco.

A branch só é reconhecida se tiver os cenários em `lab-carga/<fluxo>.js`.

## Etapa 1: entenda o projeto e me entreviste ANTES de escrever

Primeiro investigue o código, sem criar arquivos:

- **Rotas e telas:** `routes/*.php` (ou `php artisan route:list`), controllers, form requests, views/componentes, middlewares e policies. Anote métodos HTTP, campos dos formulários e regras de validação.
- **Login e perfis:** rota de login, campo de identificação (email, CPF, matrícula...), perfis/roles e o que cada um pode acessar.
- **Mapa de fluxos:** liste TODOS os fluxos de uso que encontrar (navegação, listagens com filtro e paginação, buscas, dashboards, relatórios, formulários que gravam, uploads, exportações, APIs), indicando para cada um o perfil que o usa e se parece leve ou pesado.
- **Massa de dados:** models, factories, migrations, seeders existentes e tabelas que crescem com o uso.
- **Infra do projeto:** `compose.yaml`, `Dockerfile`, filas (`QUEUE_CONNECTION`, jobs disparados nos fluxos), agendador, cache/sessão em Redis, serviços externos.

Depois, **pare e me faça perguntas** antes de escrever qualquer cenário. Apresente o mapa de fluxos e pergunte, de forma objetiva e numerada:

1. Quais fluxos são **críticos** para o negócio (não podem ficar lentos) e qual a **ordem de prioridade** para testar.
2. Quais perfis de usuário existem em produção e **em que proporção** usam o sistema (ex.: 80% consulta, 15% cadastro, 5% relatórios).
3. Quantas pessoas **chegam por hora** num dia normal e na **pior hora** (abertura, último dia de prazo, divulgação de resultado), e quantas usam ao mesmo tempo. Se só houver o total do período, estime a pior hora (ex.: 10% do total concentrado nela) e diga a conta.
4. Quais **situações reais** valem simular (ex.: abertura com pico repentino, último dia, dia do resultado em que todos abrem a mesma listagem, uma hora seguida de uso) e qual a mistura de perfis em cada uma.
5. As **metas de tempo** por tipo de acesso (ex.: páginas até 2 s, etapas de formulário até 3 s, nenhum acesso acima de 10 s, zero erros).
6. **Volume de dados** de produção nas tabelas principais (ordem de grandeza) e quais tabelas crescem mais.
7. Ações que **não podem se repetir** para o mesmo usuário (inscrição única, pagamento, envio de protocolo) e como contornar no teste.
8. Integrações externas, captcha, 2FA, limites de requisição ou e-mails que precisam ser **desligados por variável** no laboratório.
9. Se o laboratório deve **seguir o compose/Dockerfile do projeto** como está ou se há peças que eu queira comparar (outra versão de banco, Redis, mais processos PHP).
10. Algo que **não deve** ser testado.

Espere minhas respostas. Se eu não souber algo, proponha um valor razoável e diga qual assumiu.

## Etapa 2: crie os arquivos

1. `lab-carga/lab.js`: copie exatamente o conteúdo que está no fim deste prompt.
2. **Um cenário por fluxo**, em `lab-carga/<fluxo>.js` (minúsculas, sem espaços; o nome aparece no painel). Cubra **todos os fluxos relevantes**; se não der tempo para todos, **no mínimo os críticos**, e diga quais ficaram de fora.
3. `lab-carga/montagem.json` com a ordem e o peso dos fluxos combinados comigo:
   ```json
   {
     "cenarios": ["login-e-painel", "busca-processos", "cadastro-pedido"],
     "pesos": { "login-e-painel": 5, "busca-processos": 3, "cadastro-pedido": 2 },
     "niveis": [10, 50, 100, 200],
     "metas": {
       "p95_ms": 2000, "max_ms": 10000, "erros_pct": 0,
       "grupos": [{ "nome": "Etapas do formulário", "prefixo": "POST /inscricao", "p95_ms": 3000 }],
       "pico_producao": "300 logins/min às 8h no primeiro dia de inscrição"
     }
   }
   ```
   - `cenarios`: os fluxos na **ordem de prioridade** (os críticos primeiro), **cada um uma vez**; é a ordem em que o laboratório roda. Para um fluxo pesar mais no tráfego misto, aumente o peso dele, não o repita.
   - `pesos`: a proporção de uso de cada fluxo, usada no tráfego misto (todos ao mesmo tempo, como na vida real).
   - `niveis`: carga a testar, indo do uso normal até acima do pior momento informado (usuários simultâneos ou, no modo de chegadas, pessoas por minuto).
   - `metas`: as metas de tempo combinadas: `p95_ms` geral, `max_ms` (nenhum acesso acima disso), `erros_pct` e, em `grupos`, metas próprias para requisições cujo nome começa com `prefixo`.
   - `pico_producao`: o pico real informado na entrevista, em texto curto (até 200 caracteres). Não é avaliado; aparece no relatório para comparar a carga testada com a real. Omita se eu não souber.
   - Só inclua peças do ambiente (`banco_imagem`, `redis`, `php_ini`...) se eu pedir para fixá-las.
   - Se combinarmos uma hipótese de homologação, registre-a em `variantes` com `descricao` dizendo o que é suposição, mais as peças (`ambiente`, `compose_entrada`, `compose_artisan`, CPU/memória, `sem_keepalive`, `sem_jit`...). Use os serviços reais e não declare que o laboratório reproduz a infraestrutura real. Variantes não alteram cenários, carga nem metas.
4. `database/seeders/LabCargaSeeder.php`, com a massa de dados.
5. `app/Providers/LabCargaServiceProvider.php`: copie exatamente o conteúdo que está no fim deste prompt e registre o provider em `bootstrap/providers.php` (Laravel 11 ou mais novo) ou na lista `providers` de `config/app.php` (Laravel 10 ou anterior). Com ele, o relatório mostra consultas, memória, CPU e tempo dentro do PHP por rota, além de pilhas de requisições lentas. O laboratório define o limite do vigia a partir de `max_ms` (3–30 s, 10 s sem meta). Só age com `LAB_CARGA=sim`; em produção não faz nada. Para a pilha, a imagem precisa de `pcntl` e FPM/Apache/CGI; a imagem padrão já tem. O vigia usa `SIGALRM`: avise se o projeto usa esse sinal. Octane e outros servidores concorrentes não usam o vigia.

## Regras dos cenários

- **Uma jornada por iteração:** o cenário descreve a jornada completa de UMA pessoa, do início ao fim, em `export default function () { ... }` (ex.: entrar, preencher as etapas, enviar os anexos, finalizar, abrir o comprovante). No modo "pessoas por minuto" do laboratório, cada iteração é uma pessoa nova chegando.
- **A carga vem do painel:** não defina `vus`, `duration`, `stages`, `iterations` nem `scenarios` em `options`.
- **Use as funções do lab.js:** `entrar`, `abrir`, `enviar`, `json`, `sair`, `pausa` e `execucao`. Elas cuidam do token CSRF e dos cookies de sessão, e já verificam se cada resposta deu certo.
- **URLs:** a base vem de `__ENV.BASE_URL` (o lab.js já trata disso). Escreva só caminhos, como `/dashboard`.
- **Realismo:** siga o caminho que uma pessoa percorre (abrir a tela, carregar a listagem, filtrar, abrir o detalhe, gravar), incluindo as requisições que a tela dispara (APIs, autocompletes). Varie filtros, páginas e ids para não medir só o cache.
- **Contas diferentes:** cada usuário virtual deve usar uma conta própria, criada pelo seeder. `execucao.vu.idInTest` vale 1, 2, 3...
- **Pausas:** ponha `pausa()` entre as ações, como uma pessoa que lê a tela antes de clicar.
- **Nomes para agrupar:** requisições com partes variáveis na URL precisam de nome, por exemplo ``abrir(`/processos/${id}`, 'GET /processos/{id}')``.
- **Ids existentes:** use só ids que existem na massa, entre 1 e o total criado pelo seeder. Valores configuráveis vêm de `__ENV`, com padrão: `parseInt(__ENV.LAB_USUARIOS || '200', 10)`.
- **Formulários:** envie todos os campos obrigatórios, com valores que passem na validação.
- **Upload:** `http.file(open('./fixtures/arquivo.pdf', 'b'), 'arquivo.pdf', 'application/pdf')`, com o arquivo em `lab-carga/fixtures/` (importe `http` de `k6/http`). Use anexos pequenos (dezenas de KB) e leia cada um uma vez, num módulo compartilhado: cada usuário virtual guarda a própria cópia.
- **Memória do gerador:** cada usuário virtual tem a própria cópia do que o `setup()` devolve, e no tráfego misto o laboratório roda o `setup()` de **todos** os fluxos e entrega o resultado completo a cada usuário: a memória cresce com usuários × fluxos e o k6 é encerrado ao passar do limite. Não baixe manifestos da aplicação nem devolva listas inteiras de contas no `setup()`. Calcule login e ids pelo índice (`execucao.vu.idInTest`, `execucao.scenario.iterationInTest`), seguindo a sequência criada pelo seeder. Se uma lista for inevitável, grave-a num arquivo em `lab-carga/` e leia com `new SharedArray('nome', () => JSON.parse(open('./arquivo.json')))` de `k6/data`, que guarda uma cópia só para todos os usuários.
- **Ações que não podem repetir:** use uma conta diferente a cada iteração (`execucao.scenario.iterationInTest`) e crie contas suficientes no seeder.
- **Serviços externos:** não chame e-mail, APIs de terceiros ou pagamento. Se um fluxo depender deles, pule essa parte e me avise.
- **Conferir o conteúdo:** para verificar mais que o status HTTP, use `check` do k6 (por exemplo, se a listagem trouxe linhas).

## Regras do LabCargaSeeder

- **Ambiente:** roda depois das migrations, numa base vazia, só no laboratório. Chame antes os seeders essenciais do projeto (roles, permissões, tabelas de domínio).
- **Trava contra produção:** o laboratório sempre define `LAB_CARGA=sim`. Se quiser impedir que o seeder rode fora dele, use exatamente essa variável (`env('LAB_CARGA') === 'sim'`); não invente outras obrigatórias.
- **Volume:** o informado na entrevista, parecido com o de produção. Sem resposta, use de milhares a dezenas de milhares de registros nas tabelas principais e diga o que assumiu.
- **Dados sempre iguais:** `fake()->seed(1234)` no início.
- **Rapidez:** insira em lotes de 1000 (`Model::insert()` ou `DB::table()->insert()`), não com `factory()->create()` um a um. Gere a senha uma vez só, com `Hash::make`, e reaproveite.
- **Tamanhos configuráveis:** use variáveis de ambiente com padrão, como `env('LAB_USUARIOS', 200)`.
- **Usuários de teste:** login previsível (`usuario{n}@carga.local`, ou CPF/matrícula em sequência) e senha `env('SENHA', 'password')`, com o perfil e as permissões que os fluxos exigem; contas suficientes para o maior nível de usuários.

## Ao terminar, me diga

- a tabela de cobertura: fluxo, cenário, prioridade, peso e o que ficou de fora (e por quê);
- o que o seeder cria e quantos registros;
- as variáveis de ambiente para preencher no painel (ex.: `LAB_USUARIOS=5000`), separando as obrigatórias (sem valor padrão) das opcionais;
- configurações do projeto que atrapalham o teste e precisam ser desligadas por variável (captcha, autenticação em dois fatores, limite de requisições, chamadas externas);
- como testar na minha máquina: `k6 run -e BASE_URL=http://localhost:8000 --vus 1 --iterations 1 lab-carga/<cenario>.js` (com o seeder rodado no banco local);
- o próximo passo: commitar os arquivos numa branch, enviá-la ao repositório (`git push`) e escolher essa branch no projeto, no painel do laboratório.

## Conteúdo de lab-carga/lab.js

```js
{{LAB_JS}}```

## Conteúdo de app/Providers/LabCargaServiceProvider.php

```php
{{LAB_PROVIDER}}```
