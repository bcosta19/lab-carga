<script setup lang="ts">
import { computed } from 'vue';
import { formatElapsed, formatList, calculateProgress } from '../format';
import { now } from '../clock';
import type { Run } from '../types';

const props = defineProps<{ run: Run; position: number }>();

const currentStage = computed(() => formatList(props.run.etapas).find((st) => st.status === 'rodando'));
const currentPct = computed(() => calculateProgress(props.run.barra, now.value));

const remainingText = computed(() => {
  const b = props.run.barra;
  if (props.run.status !== 'executando' || !b.total) return '';
  let done = b.feito;
  if (b.inicio) done += Math.min((now.value - b.inicio) / 1000, b.est * 0.95);
  const min = Math.ceil(Math.max(0, b.total - done) / 60);
  return min <= 1 ? 'falta cerca de 1 min' : `faltam cerca de ${min} min`;
});

const elapsedText = computed(() => formatElapsed(props.run.iniciada_em, props.run.terminada_em, now.value));
const queueText = computed(() => (props.position ? `Na fila: posição ${props.position}.` : 'Na fila.'));
</script>

<template>
  <div class="card live-card">
    <div v-if="run.status === 'na_fila'" class="live-header">
      <div>
        <b>{{ queueText }}</b>
        <p class="muted small">O teste começa quando o anterior terminar. Pode fechar esta página; o resultado
          fica salvo.</p>
      </div>
      <span class="pulse-dot" aria-hidden="true"></span>
    </div>
    <div v-else class="live-header">
      <div>
        <b>{{ currentStage ? currentStage.nome : 'Preparando o ambiente…' }}</b>
        <p class="muted small">Rodando há {{ elapsedText }}<template v-if="remainingText">, {{ remainingText }}</template>.
          Pode fechar esta página; o resultado fica salvo.</p>
      </div>
      <b class="live-pct">{{ currentPct }}%</b>
    </div>
    <div class="progress" role="progressbar" :aria-valuenow="currentPct" aria-valuemin="0" aria-valuemax="100">
      <b :style="{ width: `${currentPct}%` }"></b>
    </div>
  </div>
</template>
