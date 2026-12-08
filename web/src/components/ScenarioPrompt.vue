<script setup lang="ts">
import { ref } from 'vue';
import { errorMessage, fetchJson } from '../api';
import CodeBlock from './CodeBlock.vue';
import type { NewRunPage } from '../types';

defineProps<{ open?: boolean }>();

const text = ref('');
const error = ref('');

async function load() {
  try {
    text.value = (await fetchJson<NewRunPage>('/api/novo')).prompt;
    error.value = '';
  } catch (err) {
    error.value = errorMessage(err);
  }
}

void load();
</script>

<template>
  <details :open="open">
    <summary class="cursor-pointer">Prompt para agente de IA</summary>
    <p class="small">Cole no agente de IA (Claude Code, Copilot, Cursor...) aberto na pasta do projeto. Ele gera os
      cenários, o <code>LabCargaSeeder</code> e o <code>lab-carga/montagem.json</code>; revise, faça commit e push.</p>
    <p v-if="error" class="error" role="alert">
      {{ error }} <button class="btn secondary small" type="button" @click="load">Tentar novamente</button></p>
    <CodeBlock v-else-if="text" language="markdown" title="prompt para o agente" :code="text" max-height="320px" />
  </details>
</template>
