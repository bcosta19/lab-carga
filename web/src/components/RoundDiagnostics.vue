<script setup lang="ts">
import { computed } from 'vue';
import { collectionEvidence, diagnosticMessage } from '../reportDiagnostic';
import { formatDecimal, formatInteger } from '../format';
import type { LevelReport } from '../types';

const props = defineProps<{
  round: LevelReport;
  label: string;
  slowSeconds?: number;
  runId?: string;
}>();

const coverage = computed(() => collectionEvidence(props.round));
const hasIncident = computed(() => !!(
  props.round.php?.fatais?.length || props.round.php?.encerrados?.length || props.round.php?.lentas?.length ||
  props.round.banco_esperas?.lock || props.round.banco_esperas?.longas ||
  props.round.banco_esperas?.ociosas_em_transacao || props.round.banco_esperas?.log?.length || props.round.php_presos?.processos
));
// Never show query-string values from historical request labels.
const requestLabel = (value: string) => value.replace(/\?[^\s]*/g, '?[omitido]');
const seconds = (value: number) => `${formatDecimal(value)} s`;
</script>

<template>
  <details class="round-diagnostics" :open="hasIncident">
    <summary>Diagnóstico com {{ label }}<span v-if="hasIncident"> — evidências detectadas</span></summary>

    <section class="diagnostic-coverage">
      <h4>Cobertura da coleta</h4>
      <ul class="small">
        <li v-for="(line, index) in coverage" :key="index">{{ line }}</li>
      </ul>
      <p class="small muted">Uma fonte coletada sem eventos significa apenas que nenhum registro foi detectado nela.
        Amostras podem perder eventos entre coletas; dados ausentes não significam zero falhas.</p>
      <p v-if="runId && round.coleta" class="small">
        Evidências brutas (podem conter dados sensíveis):
        <a :href="`/execucoes/${encodeURIComponent(runId)}/arquivos/${round.base}-coleta.json`">cobertura</a>
        <template v-if="round.coleta.app_log?.estado === 'ok'"> ·
          <a :href="`/execucoes/${encodeURIComponent(runId)}/arquivos/${round.base}-app.log`">log PHP</a>
        </template>
        <template v-if="round.coleta.banco_esperas?.estado === 'ok'"> ·
          <a :href="`/execucoes/${encodeURIComponent(runId)}/arquivos/${round.base}-banco-esperas.tsv`">esperas do banco</a>
        </template>
        <template v-if="round.php_presos"> ·
          <a :href="`/execucoes/${encodeURIComponent(runId)}/arquivos/${round.base}-php-presos.tsv`">kernel</a>
        </template>
      </p>
    </section>

    <section>
      <h4>PHP: erros e encerramentos</h4>
      <ul v-if="round.php?.fatais?.length || round.php?.encerrados?.length" class="diagnostic-events">
        <li v-for="(fatal, index) in round.php?.fatais ?? []" :key="`fatal-${index}`">
          <b>Erro fatal ({{ formatInteger(fatal.n) }}×)</b>: <code>{{ diagnosticMessage(fatal.nome) }}</code>
        </li>
        <li v-for="(ended, index) in round.php?.encerrados ?? []" :key="`ended-${index}`">
          <b>Processo encerrado ({{ formatInteger(ended.n) }}×)</b>: <code>{{ diagnosticMessage(ended.nome) }}</code>
        </li>
      </ul>
      <p v-else class="small muted">Nenhum erro fatal ou encerramento detalhado disponível. Confira a cobertura do log
        da aplicação; isso não comprova ausência de erros.</p>
    </section>

    <section>
      <h4>Pilhas de requisições lentas</h4>
      <p class="small muted">Capturas acima de {{ slowSeconds ? `${slowSeconds} s` : 'um limite de lentidão' }}.
        O vigia exige o LabCargaServiceProvider atualizado e pcntl; o slowlog depende da configuração do PHP-FPM.
        Log da aplicação coletado não garante pilhas disponíveis, especialmente em imagens próprias.</p>
      <p v-if="!round.php?.lentas?.length" class="small muted">Nenhuma pilha disponível nesta rodada; não é possível
        concluir que nenhuma requisição ficou presa.</p>
      <details v-for="(stack, index) in round.php?.lentas ?? []" :key="index" class="diagnostic-stack">
        <summary>{{ requestLabel(stack.requisicao || 'Requisição sem rota identificada') }} — até {{ seconds(stack.segundos_max) }}</summary>
        <p class="small">Fonte: {{ stack.origem === 'aplicacao' ? 'vigia da aplicação' : 'slowlog do PHP-FPM' }};
          {{ formatInteger(stack.registros) }} registro(s), {{ formatInteger(stack.processos) }} processo(s)
          <template v-if="stack.cpu_ms !== undefined">; {{ formatDecimal(stack.cpu_ms) }} ms de CPU até a captura</template>.</p>
        <p v-if="stack.ciclo" class="small"><b>Possível recursão:</b> repetição de um ciclo de {{ stack.ciclo }} chamadas.
          Uma pilha isolada não prova recursão sem fim.</p>
        <template v-if="stack.ciclo_trechos?.length">
          <p class="small">Trechos do ciclo no projeto:</p>
          <ul class="diagnostic-frames"><li v-for="(part, i) in stack.ciclo_trechos" :key="i"><code>{{ part }}</code></li></ul>
        </template>
        <template v-if="stack.trechos_app?.length">
          <p class="small">Trechos da aplicação, do mais interno ao mais externo:</p>
          <ul class="diagnostic-frames"><li v-for="(part, i) in stack.trechos_app" :key="i"><code>{{ part }}</code></li></ul>
        </template>
        <p v-else class="small muted">Nenhum trecho do projeto identificado nesta captura; a pilha pode conter apenas bibliotecas.</p>
        <p class="small">Pilha capturada (pode estar truncada na origem):</p>
        <pre v-if="stack.pilha?.length">{{ stack.pilha.join('\n') }}</pre>
        <p v-else class="small muted">Quadros da pilha não disponíveis.</p>
      </details>
    </section>

    <section>
      <h4>Esperas do banco</h4>
      <template v-if="round.banco_esperas">
        <p class="small">{{ formatInteger(round.banco_esperas.amostras) }} registro(s) nas amostras;
          {{ formatInteger(round.banco_esperas.lock) }} esperando lock;
          {{ formatInteger(round.banco_esperas.ociosas_em_transacao) }} em transação aberta e parada;
          {{ formatInteger(round.banco_esperas.longas) }} com consulta acima de 5 s;
          maior duração {{ seconds(round.banco_esperas.consulta_s_max) }}.</p>
        <p class="small muted">São observações, não sessões únicas. As consultas são padrões normalizados, sem os valores literais;
          não estão vinculadas a uma requisição específica.</p>
        <div v-if="round.banco_esperas.consultas?.length" class="table-wrap">
          <table>
            <thead><tr><th scope="col">Consulta normalizada</th><th scope="col" class="num">Observações</th></tr></thead>
            <tbody><tr v-for="(query, index) in round.banco_esperas.consultas" :key="index">
              <td><code>{{ query.nome }}</code></td><td class="num">{{ formatInteger(query.n) }}</td>
            </tr></tbody>
          </table>
        </div>
        <ul v-if="round.banco_esperas.log?.length" class="small">
          <li v-for="(event, index) in round.banco_esperas.log" :key="index">Log do banco: {{ event.nome }} ({{ formatInteger(event.n) }}×)</li>
        </ul>
      </template>
      <p v-else class="small muted">Sem registros detalhados de espera disponíveis. Confira a cobertura das amostras e
        do log do banco antes de concluir sobre locks ou consultas demoradas.</p>
    </section>

    <section>
      <h4>Processos PHP no kernel</h4>
      <template v-if="round.php_presos">
        <p class="small">{{ formatInteger(round.php_presos.processos) }} processo(s) demorado(s),
          até {{ seconds(round.php_presos.segundos_max) }};
          {{ formatInteger(round.php_presos.sem_cpu) }} com pouca CPU observada.</p>
        <p class="small muted">Pouca CPU é compatível com espera (banco, rede, E/S, trava ou limite do container),
          mas não identifica a causa. Os estados abaixo são retratos do kernel.</p>
        <ul class="small"><li v-for="(state, index) in round.php_presos.estados ?? []" :key="index">
          <code>{{ state.nome }}</code>: {{ formatInteger(state.n) }} amostra(s)
        </li></ul>
        <ul v-if="round.php_presos.requisicoes?.length" class="small">
          <li v-for="(request, index) in round.php_presos.requisicoes" :key="index">
            <code>{{ requestLabel(request.nome) }}</code>: {{ formatInteger(request.n) }} amostra(s)
          </li>
        </ul>
      </template>
      <p v-else class="small muted">Sem evidências detalhadas do kernel disponíveis. Isso não comprova ausência de
        processos presos; a coleta depende do status do PHP-FPM e das permissões do container.</p>
    </section>

    <section>
      <h4>Login e reaproveitamento de sessão por fluxo</h4>
      <div v-if="round.sessoes?.length" class="table-wrap">
        <table>
          <thead><tr><th scope="col">Fluxo</th><th scope="col" class="num">Iterações</th><th scope="col" class="num">Logins</th><th scope="col" class="num">Logouts</th></tr></thead>
          <tbody><tr v-for="(session, index) in round.sessoes" :key="index">
            <td><code>{{ session.cenario }}</code></td>
            <td class="num">{{ formatInteger(session.iteracoes) }}</td>
            <td class="num">{{ formatInteger(session.logins) }}</td>
            <td class="num">{{ formatInteger(session.logouts) }}</td>
          </tr></tbody>
        </table>
      </div>
      <p v-else class="small muted">Contagens de login e iterações não disponíveis nesta rodada; não é possível avaliar o reaproveitamento.</p>
      <p class="small muted">Logins (POST) e logouts (POST/GET) são reconhecidos pelo nome das rotas.
        Login em quase toda iteração pode indicar que o teste mede o hash da senha em vez das telas.
        Menos logins que iterações é compatível com reaproveitamento, mas os contadores não provam que a sessão permaneceu válida.</p>
    </section>
    <p class="small muted">Valores de variáveis, cookies e corpos de requisições não são adicionados aqui.
      Mensagens e caminhos da aplicação ainda podem conter dados sensíveis: revise antes de compartilhar.</p>
  </details>
</template>

<style scoped>
.round-diagnostics > section { margin: 18px 0; }
.round-diagnostics h4 { font-size: 14px; margin: 0 0 8px; }
.diagnostic-coverage { border-left: 2px solid var(--border-strong); padding-left: 14px; }
.diagnostic-events, .diagnostic-frames { padding-left: 20px; }
.diagnostic-events li, .diagnostic-frames li { margin: 5px 0; overflow-wrap: anywhere; }
.diagnostic-stack summary { overflow-wrap: anywhere; }
.round-diagnostics pre { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
