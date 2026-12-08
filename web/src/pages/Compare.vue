<script setup lang="ts">
import { ref } from 'vue';
import { useRoute } from 'vue-router';
import { errorMessage, fetchJson } from '../api';
import Box from '../components/Box.vue';
import Badge from '../components/Badge.vue';
import { formatDecimal, formatList, formatMs, formatPct, formatDate } from '../format';
import type { SavedRun, ComparePage } from '../types';
import { setPageTitle } from '../title';

const route = useRoute();
const ids = ([] as unknown[]).concat(route.query.id ?? []).map(String);
const pageData = ref<ComparePage | null>(null);
const error = ref('');
setPageTitle('Comparação');

const params = new URLSearchParams();
for (const id of ids) params.append('id', id);

fetchJson<ComparePage>(`/api/comparar?${params}`)
  .then((p) => (pageData.value = p))
  .catch((err) => (error.value = errorMessage(err)));

function baselineUrl(id: string): string {
  const p = new URLSearchParams();
  p.append('id', id);
  for (const other of ids) if (other !== id) p.append('id', other);
  return `/comparar?${p}`;
}

type Diff = { text: string; className: string };

function formatDiff(
  base: number | null | undefined,
  val: number | null | undefined,
  noise: number,
): Diff {
  if (base == null || val == null || base <= 0) return { text: 'sem delta', className: 'muted' };
  const d = ((val - base) * 100) / base;
  const sign = d > 0 ? '+' : '';
  let outcome = 'pior';
  let className = 'worse';
  if (Math.abs(d) < noise) {
    outcome = 'empate';
    className = '';
  } else if (d < 0) {
    outcome = 'melhor';
    className = 'better';
  }
  return { text: `${sign}${formatDecimal(d)}% (${outcome})`, className };
}

function versionTitle(idx: number): string {
  return idx === 0 ? 'Referência' : `Versão ${idx + 1}`;
}

function runLabel(run: SavedRun): string {
  return `${run.branch || run.projeto}${run.commit ? '@' + run.commit.slice(0, 8) : ''}`;
}
</script>

<template>
  <div v-if="error" class="error">{{ error }}</div>
  <p v-else-if="!pageData" class="muted">Carregando…</p>
  <template v-else>
    <h1>Comparação de testes</h1>
    <p>A primeira versão é a referência para os deltas de p95.</p>
    <div class="grid grid-cols-[repeat(auto-fit,minmax(210px,1fr))] gap-3 my-[18px]">
      <Box v-for="(run, i) in pageData.comparacao.execucoes" :key="run.id" :title="versionTitle(i)">
        <RouterLink :to="`/execucoes/${run.id}`"><b>{{ runLabel(run) }}</b></RouterLink>
        <br />{{ formatDate(run.criada_em) }} · {{ run.solicitante }}<br />
        <Badge :level="pageData.comparacao.relatorios[i]!.veredito.nivel" />
        {{ pageData.comparacao.relatorios[i]!.veredito.titulo }}
        <div v-if="i > 0"><a :href="baselineUrl(run.id)">Usar como referência</a></div>
      </Box>
    </div>
    <div v-for="(diffList, i) in pageData.diferencas" :key="i">
      <div v-if="formatList(diffList).length" class="warning my-3">
        Versão {{ i + 1 }}: as condições diferem da referência; a diferença pode não vir do código.
        <ul><li v-for="(d, j) in formatList(diffList)" :key="j">{{ d }}</li></ul>
      </div>
    </div>
    <p class="muted">Empate quando o delta absoluto é menor que a faixa de ruído. A faixa é calculada por métrica e
      nível a partir das repetições da referência; sem dados comparáveis, usa ±10%.</p>
    <template v-for="c in formatList(pageData.comparacao.cenarios)" :key="c.nome">
      <h2>Cenário <code>{{ c.nome }}</code></h2>
      <h3>Resultados por nível</h3>
      <div class="table-wrap [&_th]:align-top [&_td]:align-top">
        <table>
          <thead>
            <tr>
              <th>Usuários</th>
              <th v-for="(run, i) in pageData.comparacao.execucoes" :key="run.id">
                {{ versionTitle(i) }}<br /><span class="normal-case tracking-normal font-sans text-[13px] text-text">{{ runLabel(run) }}</span>
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in formatList(c.linhas)" :key="row.vus">
              <th>
                {{ row.vus }}<template v-if="row.ruido_medido"><br /><small
                  class="text-faint font-mono text-[11px] leading-[1.5]"
                >ruído medido ±{{ formatDecimal(row.ruido) }}%</small></template>
              </th>
              <td v-for="(lvl, i) in row.versoes" :key="i">
                <template v-if="lvl">
                  <Badge :level="lvl.status" /> p95 {{ formatMs(lvl.p95) }}<br />
                  <template v-if="i > 0">
                    <span class="delta" :class="formatDiff(row.versoes[0]?.p95, lvl.p95, row.ruido).className">{{
                      formatDiff(row.versoes[0]?.p95, lvl.p95, row.ruido).text
                    }}</span><br />
                  </template>
                  {{ formatDecimal(lvl.req_s) }} req/s · {{ formatPct(lvl.erros_pct) }} erros
                </template>
                <span v-else>–</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <h3>p95 por endpoint e nível</h3>
      <div class="table-wrap [&_th]:align-top [&_td]:align-top">
        <table>
          <thead>
            <tr>
              <th>Endpoint</th>
              <th>Usuários</th>
              <th v-for="(run, i) in pageData.comparacao.execucoes" :key="run.id">
                {{ versionTitle(i) }}<br /><span class="normal-case tracking-normal font-sans text-[13px] text-text">{{ runLabel(run) }}</span>
              </th>
            </tr>
          </thead>
          <tbody v-for="ep in formatList(c.endpoints)" :key="ep.nome">
            <tr v-for="lvl in formatList(ep.niveis)" :key="lvl.vus">
              <th><code>{{ ep.nome }}</code></th>
              <td>
                {{ lvl.vus }}<template v-if="lvl.ruido_medido"><br /><small
                  class="text-faint font-mono text-[11px] leading-[1.5]"
                >ruído medido ±{{ formatDecimal(lvl.ruido) }}%</small></template>
              </td>
              <td v-for="(val, i) in lvl.versoes" :key="i">
                <template v-if="val != null">
                  {{ formatMs(val) }}<br />
                  <span v-if="i > 0" class="delta" :class="formatDiff(lvl.versoes[0], val, lvl.ruido).className">{{
                    formatDiff(lvl.versoes[0], val, lvl.ruido).text
                  }}</span>
                </template>
                <span v-else>–</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
    <p v-if="!formatList(pageData.comparacao.cenarios).length" class="muted">As execuções não têm cenários no relatório.</p>
  </template>
</template>
