<script setup lang="ts">
import Box from '../components/Box.vue';
import CodeBlock from '../components/CodeBlock.vue';

const scenarioExample = `import { entrar, abrir, enviar, sair, pausa, execucao } from './lab.js';

export default function () {
    // Cada usuário virtual com uma conta diferente, criada pelo seeder.
    entrar(\`usuario\${execucao.vu.idInTest}@carga.local\`, 'password');
    pausa();
    abrir('/dashboard');
    pausa();
    abrir(\`/processos/\${1 + Math.floor(Math.random() * 1000)}\`, 'GET /processos/{id}');
    pausa();
    enviar('/processos', { titulo: 'Teste' });
    sair();
}`;

const setupExample = `{
  "cenarios": ["login-e-painel", "busca-processos", "cadastro-pedido"],
  "pesos": { "login-e-painel": 5, "busca-processos": 3, "cadastro-pedido": 2 },
  "niveis": [10, 50, 100, 200],
  "metas": {
    "p95_ms": 2000, "max_ms": 10000, "erros_pct": 0,
    "grupos": [{ "nome": "Etapas do formulário", "prefixo": "POST /inscricao", "p95_ms": 3000 }],
    "pico_producao": "300 logins/min às 8h no primeiro dia de inscrição"
  },
  "ambiente": "compose",
  "banco": "pgsql",
  "banco_imagem": "postgres:16-alpine",
  "redis": true
}`;

const zipCommands = `git archive --format=zip -o projeto.zip HEAD      # só o que está commitado
# ou: zip -r projeto.zip . -x "vendor/*" "node_modules/*" ".git/*" ".env"`;
</script>

<template>
  <div class="max-w-[860px] [&_.box]:mb-3.5 [&_pre]:overflow-x-auto [&_details]:mt-3">
    <h1>Como testar um projeto</h1>
    <p class="muted mb-6">Você cola o link do repositório; um agente de IA prepara os fluxos de teste; o laboratório
      testa sozinho a cada commit. Ninguém precisa escrever cenários à mão.</p>

    <Box title="1. Cole o link do repositório">
      <p>Em <RouterLink to="/novo">Novo teste</RouterLink>, cole o link como aparece no navegador
        (GitLab ou GitHub, inclusive privados). O laboratório descobre o nome, a branch padrão, o banco e o ambiente
        (Dockerfile ou <code>compose.yaml</code> do projeto) e abre a página do projeto.</p>
      <p><RouterLink class="btn" to="/novo">Colar o link</RouterLink></p>
    </Box>

    <Box title="2. Deixe um agente de IA preparar os fluxos">
      <p>A <RouterLink to="/projetos">página do projeto</RouterLink> mostra em <b>Preparar o projeto</b> se a branch já
        tem cenários e traz o prompt pronto. Abra o agente (Claude Code, Copilot, Cursor...) na pasta do projeto e cole o
        prompt. Ele investiga rotas, formulários e login, pergunta quais fluxos são críticos e quanto cada um é usado, e
        gera:</p>
      <ul>
        <li><code>lab-carga/&lt;fluxo&gt;.js</code>: um cenário por fluxo, com pausas como as de um usuário real;</li>
        <li><code>database/seeders/LabCargaSeeder.php</code>: usuários e volume de dados próximos dos de produção;</li>
        <li><code>lab-carga/montagem.json</code>: pesos dos fluxos, níveis de carga, metas e peças do ambiente.</li>
      </ul>
      <p>Faça commit e push na branch padrão. É só isso: quando os cenários chegam, o primeiro teste entra na fila.</p>
    </Box>

    <Box title="3. Acompanhe e compare">
      <p>Cada commit novo na branch padrão é testado de novo com a mesma montagem (dá para desligar nas configurações
        do projeto). Para testar outra branch, tag ou commit, escolha a versão na página do projeto. Compare
        testes da mesma condição para ver se uma mudança melhorou ou piorou o desempenho.</p>
      <p><RouterLink to="/metricas">Entenda as métricas e saiba o que investigar</RouterLink></p>
      <p class="small muted">Os resultados descrevem o ambiente testado, não garantem a mesma capacidade em produção.</p>
    </Box>

    <Box title="O que revisar no que o agente gerou">
      <ul>
        <li><b>Fluxos:</b> os críticos e os mais pesados estão lá (login, listagens com filtro, relatórios, formulários
          longos)?</li>
        <li><b>Pesos:</b> a proporção entre os fluxos parece a de um dia real? Cada fluxo aparece uma vez em
          <code>cenarios</code>; repetidos são ignorados.</li>
        <li><b>Massa de dados:</b> o seeder cria volumes parecidos com os de produção? Uma listagem com 10 registros é
          sempre rápida e engana o teste.</li>
        <li><b>Dados de teste:</b> nada de credenciais, <code>.env</code> nem informações pessoais de produção. O
          laboratório configura banco, <code>APP_KEY</code> e modo produção; outras variáveis vão no painel.</li>
        <li><b>Metas:</b> o tempo de resposta e a taxa de erros aceitáveis estão em <code>lab-carga/montagem.json</code>.
        </li>
        <li><b>Memória do gerador:</b> o <code>setup()</code> devolve só o que o fluxo usa? Listas inteiras de contas
          ou um manifesto baixado da aplicação viram uma cópia por usuário e derrubam o k6 no tráfego misto.</li>
      </ul>

      <details>
        <summary class="cursor-pointer">Referência: como é um cenário</summary>
        <p>Cada arquivo <code>.js</code> em <code>lab-carga/</code> é o que <b>um</b> usuário faz no sistema; quantos
          usuários simultâneos e por quanto tempo vem do painel ou do <code>montagem.json</code>.</p>
<CodeBlock language="javascript" title="lab-carga/exemplo.js" :code="scenarioExample" />
        <ul class="small">
          <li><code>pausa()</code> entre as ações: usuários reais leem a tela antes de clicar.</li>
          <li>O 2º argumento de <code>abrir</code> é o nome no relatório: junta URLs diferentes da mesma tela.</li>
          <li>Login com CPF ou matrícula: <code>entrar(cpf, senha, { campo: 'cpf' })</code>.</li>
          <li>Vale qualquer recurso do <a href="https://grafana.com/docs/k6/latest/" target="_blank">k6</a>, exceto
            <code>vus</code>, <code>duration</code> e <code>scenarios</code>: o painel controla a carga.</li>
          <li>Cada usuário tem a própria cópia do que o <code>setup()</code> devolve e dos arquivos lidos com
            <code>open()</code>. No tráfego misto, o laboratório roda o <code>setup()</code> de todos os fluxos e
            entrega o resultado completo a cada usuário: a memória cresce com usuários × fluxos. Prefira contas
            previsíveis calculadas pelo índice (<code>execucao.vu.idInTest</code>); listas grandes vão num arquivo em
            <code>lab-carga/</code>, lido com <code>SharedArray</code> de <code>k6/data</code> (uma cópia para
            todos), e anexos de upload devem ser pequenos.</li>
          <li>Para conferir na sua máquina:
            <code>k6 run -e BASE_URL=http://localhost:8000 --vus 1 --iterations 1 lab-carga/exemplo.js</code></li>
        </ul>
        <p class="small">O <a href="/modelo.zip">modelo</a> traz as funções prontas (<code>lab-carga/lab.js</code>), um
          cenário de exemplo e um seeder; o agente parte dele.</p>
      </details>

      <details>
        <summary class="cursor-pointer">Referência: <code>lab-carga/montagem.json</code></summary>
<CodeBlock language="json" title="lab-carga/montagem.json" :code="setupExample" />
        <ul class="small">
          <li><code>cenarios</code>: os fluxos na ordem de prioridade (os críticos primeiro), cada um uma vez; é a ordem
            em que rodam.</li>
          <li><code>pesos</code>: a proporção de uso de cada fluxo quando todos rodam ao mesmo tempo.</li>
          <li><code>niveis</code>: usuários simultâneos a testar ou, com <code>"perfil": "chegadas"</code>, pessoas por
            minuto (a <code>situacao</code> pode ser <code>normal</code>, <code>abertura</code>,
            <code>sobrecarga</code> ou <code>hora</code>).</li>
          <li><code>metas</code>: p95 geral, <code>max_ms</code> (nenhum acesso acima disso), erros e, em
            <code>grupos</code>, p95 próprio para as requisições cujo nome começa com <code>prefixo</code>.
            <code>pico_producao</code> registra o pico real em produção, em texto; aparece no relatório e não é avaliado.</li>
          <li><code>ambiente</code> (<code>padrao</code>, <code>dockerfile</code> ou <code>compose</code>),
            <code>banco</code>, <code>banco_imagem</code>, <code>redis</code>, <code>php_ini</code>: só para fixar
            peças do ambiente. Sem elas, vale o que o laboratório detecta.</li>
        </ul>
        <p class="small muted">As chaves são as mesmas do <code>execucao.json</code> de qualquer teste: dá para copiar
          de um teste que deu certo. Com <code>compose.yaml</code>, o laboratório sobe os serviços do projeto, troca
          banco e Redis pelas peças escolhidas e limita CPU e memória; prefira um compose de produção ao do Sail.</p>
      </details>

      <details>
        <summary class="cursor-pointer">Referência: massa de dados</summary>
        <ul class="small">
          <li>O laboratório roda <code>php artisan migrate</code> e depois o seeder escolhido.</li>
          <li>Insira em lotes (<code>insert</code> de 1000 em 1000 é muito mais rápido que
            <code>factory()->create()</code>).</li>
          <li><code>fake()->seed(1234)</code> faz os dados saírem iguais em todo teste.</li>
          <li>Tamanhos ajustáveis pelo painel: <code>env('LAB_USUARIOS', 200)</code> + variável
            <code>LAB_USUARIOS=5000</code>.</li>
        </ul>
      </details>
    </Box>

    <Box title="Sem acesso ao repositório: teste avulso por .zip">
      <p>Para alterações ainda não commitadas ou repositórios que o servidor não alcança. O teste não acompanha
        commits: cada versão precisa de um novo envio.</p>
<CodeBlock language="bash" :code="zipCommands" />
      <p class="small">Precisa ter <code>composer.json</code>, <code>composer.lock</code> e <code>artisan</code>; os
        cenários podem estar no zip, em <code>lab-carga/</code>, ou num arquivo separado.</p>
      <p><RouterLink class="btn secondary" :to="{ path: '/novo', query: { zip: '1' } }">Enviar um zip</RouterLink></p>
    </Box>
  </div>
</template>
