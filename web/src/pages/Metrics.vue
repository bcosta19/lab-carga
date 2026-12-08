<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { metricGroups, metricsCatalog, type MetricEntry, type MetricId } from '../metrics';
import Box from '../components/Box.vue';
import { useShortcuts } from '../shortcuts';

const route = useRoute();

const search = ref('');
const searchInputEl = ref<HTMLInputElement | null>(null);

useShortcuts([
  { key: '/', description: 'Buscar métricas', action: () => searchInputEl.value?.focus() },
]);

const normalizeText = (s: string) =>
  s
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase();

function matchesSearch(m: MetricEntry, term: string) {
  const haystack = [m.name, m.short, m.measures, m.howToRead, m.good, m.concerning, m.whatToDo].join(' ');
  return normalizeText(haystack).includes(term);
}

const groupAnchor = (name: string) =>
  'grupo-' +
  normalizeText(name)
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-|-$/g, '');

const allGroups = computed(() => {
  const term = normalizeText(search.value.trim());
  return metricGroups.map((g) => {
    const allItems = g.ids.map((id) => metricsCatalog[id]);
    const filteredItems = allItems.filter((m) => !term || matchesSearch(m, term));
    return {
      name: g.name,
      id: groupAnchor(g.name),
      totalCount: allItems.length,
      matchCount: filteredItems.length,
      items: filteredItems,
    };
  });
});

const referencesMatch = computed(() => {
  const term = normalizeText(search.value.trim());
  if (!term) return true;
  const content = 'referencias benchmarks latencia sla throughput little lei de little sinais de ouro golden signals sre google oom leaks p95 p50 p99 rfc http links oficial documentacao k6 laravel';
  return normalizeText(content).includes(term);
});

const activeGroupId = ref(groupAnchor(metricGroups[0]!.name));

const isReferencesActive = computed(() => activeGroupId.value === 'referencias' || activeGroupId.value === 'grupo-referencias');

const activeGroup = computed(() => {
  const found = allGroups.value.find((g) => g.id === activeGroupId.value);
  return found ?? allGroups.value[0]!;
});

const totalMatches = computed(() => {
  const metricMatches = allGroups.value.reduce((sum, g) => sum + g.matchCount, 0);
  return metricMatches + (search.value && referencesMatch.value ? 1 : 0);
});

// Auto-switch to the first matching group when search changes
watch(search, (newTerm) => {
  const term = normalizeText(newTerm.trim());
  if (term) {
    if (isReferencesActive.value && referencesMatch.value) return;
    const cur = allGroups.value.find((g) => g.id === activeGroupId.value);
    if (!cur || cur.matchCount === 0) {
      const firstWithMatches = allGroups.value.find((g) => g.matchCount > 0);
      if (firstWithMatches) {
        activeGroupId.value = firstWithMatches.id;
      } else if (referencesMatch.value) {
        activeGroupId.value = 'referencias';
      }
    }
  }
});

function selectGroup(id: string) {
  activeGroupId.value = id;
  const hash = `#${id}`;
  if (route.hash !== hash) {
    try {
      history.replaceState(history.state, '', hash);
    } catch {
      // ignore
    }
  }
}

function selectMetric(metricId: string) {
  const group = metricGroups.find((g) => g.ids.includes(metricId as MetricId));
  if (group) {
    activeGroupId.value = groupAnchor(group.name);
    try {
      history.replaceState(history.state, '', `#${metricId}`);
    } catch {
      // ignore
    }
    const scrollToTarget = () => {
      const el = document.getElementById(metricId);
      if (el) {
        el.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
        el.focus();
      }
    };
    void nextTick(scrollToTarget);
    setTimeout(scrollToTarget, 130);
  }
}

function resolveHash(hash: string) {
  if (!hash) return;
  const targetId = hash.replace(/^#/, '');

  if (targetId === 'referencias' || targetId === 'grupo-referencias') {
    activeGroupId.value = 'referencias';
    return;
  }

  const directGroup = metricGroups.find((g) => groupAnchor(g.name) === targetId);
  if (directGroup) {
    activeGroupId.value = targetId;
    return;
  }

  const metricGroup = metricGroups.find((g) => g.ids.includes(targetId as MetricId));
  if (metricGroup) {
    activeGroupId.value = groupAnchor(metricGroup.name);
    void nextTick(() => {
      const el = document.getElementById(targetId);
      if (el) {
        el.scrollIntoView({ behavior: 'smooth', block: 'start' });
        el.focus();
      }
    });
  }
}

onMounted(() => {
  if (route.hash) {
    resolveHash(route.hash);
  }
});

watch(
  () => route.hash,
  (newHash) => {
    if (newHash) resolveHash(newHash);
  },
);
</script>

<template>
  <div class="metrics-page max-w-[1000px]">
    <div class="page-header">
      <div>
        <h1>Entenda as métricas</h1>
        <p class="muted">Como ler os resultados, achar gargalos e decidir o que fazer.</p>
      </div>
    </div>

    <!-- Metas padrão e critérios de aprovação -->
    <Box title="Metas padrão de aprovação" class="mb-5">
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>Métrica</th>
              <th>Meta recomendada</th>
              <th>Alerta (Atenção)</th>
              <th>Reprovação (Crítico)</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>
                <a href="#p95" class="metric-link" @click.prevent="selectMetric('p95')">
                  p95 do tempo de resposta →
                </a>
              </td>
              <td><span class="pill-meta pill-ok">≤ 500 ms</span></td>
              <td><span class="pill-meta pill-warn">até 2× a meta</span></td>
              <td><span class="pill-meta pill-crit">acima de 2×</span></td>
            </tr>
            <tr>
              <td>
                <a href="#erros" class="metric-link" @click.prevent="selectMetric('erros')">
                  Taxa de erros (4xx / 5xx / timeout) →
                </a>
              </td>
              <td><span class="pill-meta pill-ok">≤ 1%</span></td>
              <td><span class="pill-meta pill-warn">até 5%</span></td>
              <td><span class="pill-meta pill-crit">acima de 5%</span></td>
            </tr>
            <tr>
              <td>
                <a href="#verificacoes" class="metric-link" @click.prevent="selectMetric('verificacoes')">
                  Verificações de integridade (<code>check</code>) →
                </a>
              </td>
              <td><span class="pill-meta pill-ok">≥ 99%</span></td>
              <td><span class="pill-meta pill-warn">até 5 pontos abaixo</span></td>
              <td><span class="pill-meta pill-crit">mais de 5 pontos abaixo</span></td>
            </tr>
          </tbody>
        </table>
      </div>
      <p class="muted mb-0 text-[13px] leading-relaxed">
        Um nível só conta para a capacidade se as <b>três métricas</b> ficarem na meta.
        As metas são ajustáveis na configuração de cada teste.
      </p>
    </Box>

    <!-- Barra de busca com atalho -->
    <div class="search-bar flex items-center gap-3 mb-3">
      <div class="relative flex-1 max-w-[400px]">
        <input
          ref="searchInputEl"
          v-model="search"
          type="search"
          class="w-full !pr-8"
          placeholder="Buscar métrica (ex.: p95, memória, N+1)"
          aria-label="Buscar métrica"
        >
        <span
          v-if="!search"
          class="search-shortcut"
          title="Pressione / no teclado para focar a busca"
        >/</span>
        <button
          v-else
          type="button"
          class="search-clear"
          aria-label="Limpar busca"
          @click="search = ''"
        >×</button>
      </div>
      <span v-if="search" class="search-results-label">
        {{ totalMatches }} resultado{{ totalMatches === 1 ? '' : 's' }}
      </span>
    </div>

    <!-- Navegação interativa por tópicos (renderiza só o conteúdo selecionado) -->
    <div class="topics-container">
      <div class="topics-header">
        <span class="topics-title">Navegue pelos tópicos:</span>
      </div>
      <div class="topic-tabs" role="tablist" aria-label="Tópicos de métricas">
        <button
          v-for="g in allGroups"
          :key="g.id"
          type="button"
          role="tab"
          class="topic-button"
          :class="{
            'active': activeGroupId === g.id,
            'dimmed': search && g.matchCount === 0,
            'highlighted': search && g.matchCount > 0,
          }"
          :aria-selected="activeGroupId === g.id"
          @click="selectGroup(g.id)"
        >
          <span class="topic-dot" aria-hidden="true"></span>
          <span class="topic-label">{{ g.name }}</span>
          <span class="topic-badge">
            {{ search ? g.matchCount : g.totalCount }}
          </span>
        </button>

        <!-- Botão especial para a Seção de Referências -->
        <button
          type="button"
          role="tab"
          class="topic-button topic-button--refs"
          :class="{
            'active': isReferencesActive,
            'dimmed': search && !referencesMatch,
            'highlighted': search && referencesMatch,
          }"
          :aria-selected="isReferencesActive"
          @click="selectGroup('referencias')"
        >
          <span class="topic-dot topic-dot--refs" aria-hidden="true"></span>
          <span class="topic-label">Referências e Boas Práticas</span>
          <span class="topic-badge">Guia</span>
        </button>
      </div>
    </div>

    <!-- Área de leitura com transição suave exclusiva (sem recarregar o cabeçalho, metas ou botões) -->
    <Transition name="topic-fade" mode="out-in">
      <!-- Conteúdo do tópico: Referências -->
      <div
        v-if="isReferencesActive"
        key="referencias"
        class="topic-content"
        role="tabpanel"
        aria-label="Referências e Boas Práticas"
      >
      <div class="topic-banner">
        <h2 class="topic-banner-title">
          <span class="topic-banner-bullet"></span>
          Referências, Benchmarks e Modelos de Capacidade
        </h2>
        <span class="topic-banner-count">Guia de Engenharia e SRE</span>
      </div>

      <div class="metrics-grid">
        <!-- 1. Linhas de Base Recomendadas -->
        <Box title="Linhas de base recomendadas (Benchmarks da Indústria)">
          <p class="m-0 mb-3 font-medium">Valores de referência para aplicações web e APIs RESTful em produção:</p>
          <div class="table-wrap mb-3">
            <table>
              <thead>
                <tr>
                  <th>Dimensão</th>
                  <th>Excelente</th>
                  <th>Adequado (Aceitável)</th>
                  <th>Crítico / Ponto de Atenção</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td><b>Latência (p95)</b></td>
                  <td>&lt; 200 ms</td>
                  <td>200 ms a 500 ms</td>
                  <td>&gt; 1.000 ms (risco elevado de timeout e abandono)</td>
                </tr>
                <tr>
                  <td><b>Utilização de CPU</b></td>
                  <td>50% a 70%</td>
                  <td>70% a 85%</td>
                  <td>&gt; 85% (saturação de fila exponencial)</td>
                </tr>
                <tr>
                  <td><b>Consumo de Memória</b></td>
                  <td>Estável entre rodadas</td>
                  <td>Pico &lt; 80% do limite</td>
                  <td>&gt; 90% ou vazamento contínuo (risco de OOM Killer)</td>
                </tr>
                <tr>
                  <td><b>Tempo de Conexão</b></td>
                  <td>&lt; 10 ms</td>
                  <td>10 ms a 30 ms</td>
                  <td>&gt; 50 ms (servidor web ou PHP-FPM enfileirando)</td>
                </tr>
                <tr>
                  <td><b>Taxa de Erros</b></td>
                  <td>0%</td>
                  <td>&lt; 1%</td>
                  <td>&gt; 1% (investigar erros 500, 502, 504 ou 419 de CSRF)</td>
                </tr>
              </tbody>
            </table>
          </div>
        </Box>

        <!-- 2. Leis e Modelos de Engenharia -->
        <Box title="Conceitos e modelos matemáticos de capacidade">
          <dl class="meta-list">
            <dt>Por que p95 e não média?</dt>
            <dd>
              A média aritmética esconde distorções graves. Em testes de carga, 95% das requisições podem levar 80 ms,
              enquanto 5% demoram 8 segundos. A média parecerá tolerável (~470 ms), mas 1 em cada 20 usuários experimentará
              lentidão intolerável. O <b>p95</b> garante que 19 em cada 20 pessoas recebem a resposta dentro do limite aceitável.
            </dd>
            <dt>Lei de Little</dt>
            <dd>
              <code>L = λ × W</code>: O número médio de usuários simultâneos no sistema (<code>L</code>) é igual à vazão em
              requisições por segundo (<code>λ</code>) multiplicada pelo tempo médio de resposta (<code>W</code>). Se o tempo de resposta
              dobra por causa de lentidão, a vazão máxima que o servidor consegue entregar cai pela metade para a mesma quantidade de usuários.
            </dd>
            <dt>Os 4 Golden Signals (SRE)</dt>
            <dd>
              Segundo o livro de Engenharia de Confiabilidade de Sites (SRE) do Google, quatro sinais descrevem a saúde de qualquer sistema:
              <b>Latência</b> (tempo de resposta), <b>Tráfego</b> (vazão em req/s e VUs), <b>Erros</b> (taxa de falhas HTTP e timeouts)
              e <b>Saturação</b> (o quanto os recursos de CPU, RAM e banco estão próximos de 100%).
            </dd>
            <dt>OOM Killer</dt>
            <dd>
              <i>Out Of Memory Killer</i> é o mecanismo do kernel Linux que encerra instantaneamente o processo que mais consome memória
              quando o limite físico do container é atingido. No relatório, um OOM significa que o PHP-FPM ou worker foi morto pelo kernel,
              gerando conexões interrompidas imediatamente.
            </dd>
          </dl>
        </Box>

        <!-- 3. Checklist Rápido de Otimização Laravel -->
        <Box title="Checklist de otimização em aplicações Laravel">
          <dl class="meta-list">
            <dt>Cache de Framework</dt>
            <dd>
              Certifique-se de que o ambiente de teste executa com os caches de produção ativos:
              <code>php artisan config:cache</code>, <code>php artisan route:cache</code> e <code>php artisan view:cache</code>.
            </dd>
            <dt>Consultas N+1</dt>
            <dd>
              Monitore a métrica <i>Consultas por requisição</i>. Valores acima de 10 consultas por tela geralmente indicam
              relacionamentos do Eloquent acessados dentro de loops sem <code>with()</code> (Eager Loading).
            </dd>
            <dt>PHP-FPM e Conexões</dt>
            <dd>
              Ajuste o <code>pm.max_children</code> para ter processos suficientes para atender ao número de núcleos da máquina
              sem esgotar a memória RAM disponível. Conexões de banco devem usar pool ou limites adequados no <code>config/database.php</code>.
            </dd>
            <dt>OPcache</dt>
            <dd>
              Em testes de carga e produção, o OPcache deve estar sempre ativado (<code>opcache.enable=1</code>) com memória suficiente
              (<code>opcache.memory_consumption=128</code> ou superior) para evitar recompilar scripts PHP a cada requisição.
            </dd>
          </dl>
        </Box>

        <!-- 4. Documentações e Fontes Oficiais -->
        <Box title="Documentação e fontes oficiais">
          <ul class="sources-list">
            <li>
              <a href="https://k6.io/docs/" target="_blank" rel="noopener noreferrer">
                <b>k6 Documentation</b>
              </a>
              <span> — Guia oficial de testes de carga, cenários de VU, métricas e limites de iteração.</span>
            </li>
            <li>
              <a href="https://sre.google/sre-book/monitoring-distributed-systems/" target="_blank" rel="noopener noreferrer">
                <b>Google Site Reliability Engineering (SRE)</b>
              </a>
              <span> — Capítulo oficial sobre monitoramento de sistemas distribuídos e os 4 Sinais de Ouro.</span>
            </li>
            <li>
              <a href="https://laravel.com/docs/deployment" target="_blank" rel="noopener noreferrer">
                <b>Laravel Deployment & Performance</b>
              </a>
              <span> — Recomendações oficiais de configuração de produção, drivers de cache e otimização.</span>
            </li>
            <li>
              <a href="https://developer.mozilla.org/pt-BR/docs/Web/HTTP/Status" target="_blank" rel="noopener noreferrer">
                <b>MDN Web Docs: Códigos de Status HTTP</b>
              </a>
              <span> — Especificação completa e significado de cada código de retorno 2xx, 4xx e 5xx.</span>
            </li>
          </ul>
        </Box>
      </div>
    </div>

      <!-- Conteúdo do tópico de métricas selecionado -->
      <div
        v-else
        :key="activeGroup.id"
        class="topic-content"
        role="tabpanel"
        :aria-label="activeGroup.name"
      >
      <div class="topic-banner">
        <h2 class="topic-banner-title">
          <span class="topic-banner-bullet"></span>
          {{ activeGroup.name }}
        </h2>
        <span class="topic-banner-count">
          {{ activeGroup.items.length }} métrica{{ activeGroup.items.length === 1 ? '' : 's' }}
          <template v-if="search">encontrada{{ activeGroup.items.length === 1 ? '' : 's' }}</template>
        </span>
      </div>

      <div v-if="activeGroup.items.length === 0" class="empty-topic-box">
        <p v-if="search">
          Nenhuma métrica encontrada em <b>{{ activeGroup.name }}</b> para o termo "<b>{{ search }}</b>".
        </p>
        <p v-else>Nenhuma métrica cadastrada para este tópico.</p>
        <button v-if="search" type="button" class="btn sm secondary mt-2" @click="search = ''">
          Limpar busca
        </button>
      </div>

      <div v-else class="metrics-grid">
        <Box
          v-for="m in activeGroup.items"
          :id="m.id"
          :key="m.id"
          :title="m.name"
          class="metric-box scroll-mt-24 target:border-accent target:shadow-[0_0_0_4px_var(--accent-light)]"
          tabindex="-1"
        >
          <p class="metric-short">{{ m.short }}</p>
          <dl class="meta-list">
            <dt>O que mede</dt>
            <dd>{{ m.measures }}</dd>
            <dt>Como ler</dt>
            <dd>{{ m.howToRead }}</dd>
            <dt>Bom</dt>
            <dd class="metric-good">{{ m.good }}</dd>
            <dt>Preocupante</dt>
            <dd class="metric-concern">{{ m.concerning }}</dd>
            <dt>O que fazer</dt>
            <dd>{{ m.whatToDo }}</dd>
          </dl>
        </Box>
      </div>
    </div>
    </Transition>
  </div>
</template>

<style scoped>
.metric-link {
  font-weight: 500;
  text-decoration: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.metric-link:hover {
  text-decoration: underline;
}

.pill-meta {
  display: inline-block;
  padding: 2px 8px;
  border-radius: var(--radius-xs);
  font: 500 12px/1.3 var(--font-mono);
}
.pill-ok {
  background: var(--good-bg);
  color: var(--good-text);
  border: 1px solid color-mix(in oklab, var(--good) 40%, transparent);
}
.pill-warn {
  background: var(--warn-bg);
  color: var(--warn-text);
  border: 1px solid color-mix(in oklab, var(--warn) 40%, transparent);
}
.pill-crit {
  background: var(--critical-bg);
  color: var(--critical-text);
  border: 1px solid color-mix(in oklab, var(--critical) 40%, transparent);
}

.search-shortcut {
  position: absolute;
  right: 10px;
  top: 50%;
  transform: translateY(-50%);
  display: inline-grid;
  place-items: center;
  width: 18px;
  height: 18px;
  border-radius: 4px;
  background: var(--neutral);
  box-shadow: inset 0 0 0 1px var(--border);
  color: var(--faint);
  font: 500 11px/1 var(--font-mono);
  pointer-events: none;
}

.search-clear {
  position: absolute;
  right: 8px;
  top: 50%;
  transform: translateY(-50%);
  background: transparent;
  border: 0;
  color: var(--muted);
  font-size: 16px;
  cursor: pointer;
  padding: 2px 6px;
  line-height: 1;
}
.search-clear:hover {
  color: var(--text);
}

.search-results-label {
  font: 500 12px/1 var(--font-mono);
  color: var(--muted);
}

/* Área de botões de tópicos destacados */
.topics-container {
  background: color-mix(in oklab, var(--card) 94%, var(--text));
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 14px 16px;
  margin-bottom: 22px;
  box-shadow: 0 1px 3px #00000015;
}

.topics-header {
  margin-bottom: 10px;
}

.topics-title {
  font: 600 11px/1 var(--font-mono);
  text-transform: uppercase;
  letter-spacing: .08em;
  color: var(--faint);
}

.topic-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.topic-button {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  height: 38px;
  padding: 0 14px;
  background: var(--card);
  border: 1px solid var(--border-strong);
  border-radius: var(--radius-sm);
  color: var(--muted);
  font: 550 12px/1 var(--font-mono);
  text-transform: uppercase;
  letter-spacing: .06em;
  cursor: pointer;
  user-select: none;
  white-space: nowrap;
  box-shadow: 0 1px 2px #00000022;
  transition: all var(--transition);
  position: relative;
}

.topic-button:hover {
  background: var(--neutral);
  color: var(--text);
  border-color: var(--accent);
  transform: translateY(-1px);
  box-shadow: 0 2px 6px #00000035;
}

.topic-button:active {
  transform: translateY(0);
}

.topic-button.active {
  background: color-mix(in oklab, var(--accent) 15%, var(--card));
  border-color: var(--accent);
  color: var(--text);
  box-shadow: 0 0 0 1px var(--accent), 0 3px 12px color-mix(in oklab, var(--accent) 26%, transparent);
}

.topic-button--refs {
  border-style: dashed;
}
.topic-button--refs.active {
  border-style: solid;
}

.topic-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--faint);
  flex: none;
  transition: background-color var(--transition), box-shadow var(--transition);
}

.topic-dot--refs {
  background: var(--info);
}

.topic-button:hover .topic-dot {
  background: var(--accent);
}

.topic-button.active .topic-dot {
  background: var(--accent);
  box-shadow: 0 0 7px var(--accent);
}

.topic-label {
  letter-spacing: .05em;
}

.topic-badge {
  font-size: 10.5px;
  font-weight: 700;
  padding: 2px 7px;
  border-radius: 999px;
  background: var(--neutral-strong);
  color: var(--faint);
  font-variant-numeric: tabular-nums;
  transition: all var(--transition);
}

.topic-button.active .topic-badge {
  background: color-mix(in oklab, var(--accent) 30%, transparent);
  color: var(--accent);
}

.topic-button.dimmed {
  opacity: .35;
}

.topic-button.highlighted:not(.active) {
  border-color: color-mix(in oklab, var(--accent) 55%, var(--border));
}

/* Painel de conteúdo do tópico */
.topic-content {
  display: flex;
  flex-direction: column;
  gap: 16px;
}

.topic-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--border);
  margin-bottom: 16px;
}

.topic-banner-title {
  margin: 0;
  display: inline-flex;
  align-items: center;
  gap: 10px;
  font-size: 18px;
  font-weight: 600;
  letter-spacing: -.02em;
  color: var(--text);
}

.topic-banner-bullet {
  width: 6px;
  height: 6px;
  background: var(--accent);
  flex: none;
}

.topic-banner-count {
  font: 500 12px/1 var(--font-mono);
  color: var(--faint);
  text-transform: uppercase;
  letter-spacing: .07em;
}

.empty-topic-box {
  background: var(--card);
  border: 1px dashed var(--border-strong);
  border-radius: var(--radius);
  padding: 32px 20px;
  text-align: center;
  color: var(--muted);
}

.metrics-grid {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.metric-box {
  outline: none;
  transition: border-color var(--transition), box-shadow var(--transition);
}

.metric-short {
  margin: 0 0 12px;
  font-size: 14px;
  font-weight: 500;
  color: var(--text);
}

.metric-good {
  color: var(--good-text);
  font-weight: 500;
}

.metric-concern {
  color: var(--warn-text);
  font-weight: 500;
}

.sources-list {
  list-style: none;
  padding: 0;
  margin: 0;
  display: grid;
  gap: 10px;
}
.sources-list li {
  padding: 8px 12px;
  border-radius: var(--radius-xs);
  background: var(--neutral);
  font-size: 13.5px;
  line-height: 1.5;
}
.sources-list a {
  color: var(--accent);
  text-decoration: none;
}
.sources-list a:hover {
  text-decoration: underline;
}

/* Transição suave restrita exclusivamente à área de leitura */
.topic-fade-enter-active,
.topic-fade-leave-active {
  transition: opacity 120ms ease, transform 120ms ease;
}

.topic-fade-enter-from {
  opacity: 0;
  transform: translateY(4px);
}

.topic-fade-leave-to {
  opacity: 0;
  transform: translateY(-4px);
}
</style>
