<script setup lang="ts">
import { provide } from 'vue';
import ReportView from './components/ReportView.vue';
import { formatScenarios, formatDate } from './format';
import type { Run, Report } from './types';

defineProps<{ run: Run; report: Report }>();
provide('standaloneReport', true);
</script>

<template>
  <main class="max-w-[1100px] mx-auto px-6 pt-8 pb-16">
    <p class="small muted">Relatório de teste de carga · gerado pelo Lab de carga em
      {{ formatDate(report.gerado_em) }}</p>
    <h1>{{ run.projeto }}</h1>
    <p class="muted small">{{ formatScenarios(run.parametros.cenarios) }} · {{ run.solicitante }}</p>
    <ReportView :run="run" :report="report" :download="true" />
  </main>
</template>
