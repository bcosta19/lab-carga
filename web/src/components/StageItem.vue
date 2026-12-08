<script setup lang="ts">
import Tooltip from './Tooltip.vue';
import Badge from './Badge.vue';
import {
  formatBytes,
  formatDecimal,
  formatElapsed,
  formatList,
  formatMs,
  formatCores,
  formatPct,
  serviceLabel,
} from '../format';
import { now } from '../clock';
import type { Stage, ResourceUsage } from '../types';

const PHASE_NAMES: Record<string, string> = { antes: 'antes', sobrecarga: 'com o dobro', recuperacao: 'depois' };

defineProps<{ stage: Stage; label?: string }>();

function statusSymbol(status: Stage['status']) {
  if (status === 'ok') return '✓';
  if (status === 'erro') return '✕';
  return '·';
}

function describeResource(r: ResourceUsage) {
  const cpuLimit = r.limite_cpu ? `/${formatCores(r.limite_cpu)}` : '';
  const memLimit = r.limite_mem ? `/${formatBytes(r.limite_mem)}` : '';
  const cpu = `CPU ${formatCores(r.cpu_med)}${cpuLimit} núcleo(s)`;
  return `${serviceLabel(r.servico)}: ${cpu}, memória ${formatBytes(r.mem_max)}${memLimit}`;
}
</script>

<template>
  <li :class="stage.status">
    <span class="stage-mark">
      <span v-if="stage.status === 'rodando'" class="text-spinner" aria-label="Em andamento"></span>
      <template v-else>{{ statusSymbol(stage.status) }}</template>
    </span>
    <div class="stage-body">
      <div class="stage-row">
        <span>{{ label ?? stage.nome }}</span>
        <span class="stage-time">{{ formatElapsed(stage.inicio, stage.fim, now) }}</span>
      </div>
      <div v-if="stage.rodada" class="stage-result">
        <div>
          <Badge :level="stage.rodada.status" /> <span class="val" :class="stage.rodada.status_p95">
            <b>p95 {{ formatMs(stage.rodada.p95) }}</b>
          </span> <Tooltip metric="p95" /><template v-if="stage.rodada.p95_conexao > 50">
            (espera pela conexão {{ formatMs(stage.rodada.p95_conexao) }} <Tooltip metric="conexao" />)</template>
          · p50 {{ formatMs(stage.rodada.p50) }} · máx {{ formatMs(stage.rodada.max) }}
          · {{ formatDecimal(stage.rodada.req_s) }} req/s <Tooltip metric="vazao" />
          ({{ stage.rodada.requisicoes }} requisições)
          · <span class="val" :class="stage.rodada.status_erros">erros {{ formatPct(stage.rodada.erros_pct) }}</span>
          <Tooltip metric="erros" />
          <template v-if="stage.rodada.tem_checks">· <span class="val" :class="stage.rodada.status_checks"
            >verificações {{ formatPct(stage.rodada.checks_pct) }}</span> <Tooltip metric="verificacoes" /></template>
          <template v-if="stage.rodada.sem_atendimento">· <span class="val critico"
            >{{ stage.rodada.sem_atendimento }} sem atendimento</span> <Tooltip metric="sem_atendimento" /></template>
        </div>
        <div v-if="formatList(stage.rodada.fases).length">
          <template v-for="(ph, i) in formatList(stage.rodada.fases)" :key="ph.fase">
            <template v-if="i"> · </template>{{ PHASE_NAMES[ph.fase] ?? ph.fase }}: p95 {{ formatMs(ph.p95) }},
            erros {{ formatPct(ph.erros_pct) }}
          </template>
          <template v-if="stage.rodada.recuperou !== undefined"> · <span class="val"
            :class="stage.rodada.recuperou ? 'ok' : 'critico'">{{ stage.rodada.recuperou ? 'voltou ao normal' : 'não voltou ao normal' }}</span></template>
        </div>
        <div>
          <template v-for="(r, i) in formatList(stage.rodada.recursos)" :key="r.servico">
            <template v-if="i"> · </template>{{ describeResource(r) }}
          </template> <template v-if="stage.rodada.oom">
            · <span class="val critico"><b>processo morto por falta de memória</b></span>
          </template>
        </div>
        <div v-if="formatList(stage.rodada.lentos).length">Mais lentos:
          <template v-for="(slow, i) in formatList(stage.rodada.lentos)" :key="slow.nome">
            <template v-if="i"> · </template>
            <code>{{ slow.nome }}</code> {{ formatMs(slow.p95) }}
          </template>
        </div>
      </div>
      <div v-if="stage.resumo" class="stage-result">{{ stage.resumo }}</div>
    </div>
  </li>
</template>
