<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { errorMessage, fetchJson } from '../api';
import Box from './Box.vue';
import type { Diagnostics } from '../types';

const diagnostics = ref<Diagnostics | null>(null);
const error = ref('');
const isLoading = ref(false);

const diagnosticsSummary = computed(() =>
  diagnostics.value?.ok
    ? 'laboratório pronto para os testes'
    : 'existem falhas obrigatórias: corrija antes de rodar os testes',
);

async function runDiagnostics() {
  isLoading.value = true;
  try {
    diagnostics.value = await fetchJson<Diagnostics>('/api/diagnostico');
    error.value = '';
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    isLoading.value = false;
  }
}

function checkSymbol(state: string) {
  if (state === 'ok') return '✓';
  if (state === 'aviso') return '!';
  return '✗';
}

function symbolColorClass(state: string) {
  if (state === 'ok') return 'text-good';
  if (state === 'aviso') return 'text-warn';
  return 'text-critical';
}

onMounted(runDiagnostics);
</script>

<template>
  <Box title="Diagnóstico do ambiente">
    <template #actions>
      <button class="btn small secondary" :disabled="isLoading" @click="runDiagnostics">{{
        isLoading ? 'verificando...' : 'verificar de novo'
      }}</button>
    </template>
    <p v-if="error" class="error">{{ error }}</p>
    <p v-else-if="!diagnostics" class="muted">verificando o ambiente...</p>
    <template v-else>
      <p class="font-medium" :class="diagnostics.ok ? 'text-good-text' : 'text-critical-text'">{{ diagnosticsSummary }}</p>
      <ul class="list-none p-0 m-0">
        <li v-for="v in diagnostics.verificacoes" :key="v.nome" class="py-1">
          <span class="inline-block w-[1.2em] font-bold" :class="symbolColorClass(v.estado)">{{ checkSymbol(v.estado) }}</span>
          <b>{{ v.nome }}</b> <span class="muted">{{ v.detalhe }}</span>
          <div v-if="v.dica && v.estado !== 'ok'" class="text-warn pl-[1.2em] text-[13px]">→ {{ v.dica }}</div>
        </li>
      </ul>
    </template>
  </Box>
</template>
