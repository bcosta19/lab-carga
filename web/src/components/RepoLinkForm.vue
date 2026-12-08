<script setup lang="ts">
import { ref } from 'vue';
import { useRouter } from 'vue-router';
import { sendJson, errorMessage, ApiError } from '../api';
import ScenarioPrompt from './ScenarioPrompt.vue';
import type { DuplicateProject } from '../types';

const router = useRouter();
const isSubmitting = ref(false);
const repoLink = ref('');
const duplicate = ref<DuplicateProject | null>(null);
const isJoining = ref(false);
const error = ref('');

async function createProject() {
  isSubmitting.value = true;
  error.value = '';
  duplicate.value = null;
  try {
    const { id } = await sendJson<{ id: string }>('POST', '/api/projetos', { repo: repoLink.value.trim() });
    await router.push(`/projetos/${id}`);
  } catch (err) {
    if (err instanceof ApiError && err.status === 409 && err.body) {
      duplicate.value = err.body as DuplicateProject;
    } else {
      error.value = errorMessage(err);
    }
    isSubmitting.value = false;
  }
}

async function joinDuplicate() {
  const id = duplicate.value?.projeto;
  if (!id) return;
  isJoining.value = true;
  try {
    await sendJson('POST', `/api/projetos/${encodeURIComponent(id)}/participar`);
    await router.push(`/projetos/${id}`);
  } catch (err) {
    error.value = errorMessage(err);
    isJoining.value = false;
  }
}
</script>

<template>
  <div>
    <form class="fields" @submit.prevent="createProject">
      <div v-if="error" class="error" role="alert">{{ error }}</div>
      <fieldset>
        <legend>Link do repositório</legend>
        <div class="field">
          <label class="title" for="repo">Cole o link do repositório</label>
          <input
            id="repo"
            v-model="repoLink"
            type="text"
            name="repo"
            required
            autocomplete="off"
            spellcheck="false"
            placeholder="https://gitlab.exemplo.gov.br/grupo/app"
            @input="duplicate = null"
          >
          <div class="help">Aceita o link do navegador (HTTPS) ou o endereço SSH. O laboratório descobre nome,
            branch padrão, banco e ambiente, roda o primeiro teste e repete a cada commit na branch padrão.</div>
          <div class="help">Repositórios privados usam a chave SSH do servidor; sem acesso, fale com quem administra
            o laboratório.</div>
        </div>
      </fieldset>
      <div v-if="duplicate" class="info-box" role="alert">
        <p class="mt-0">Este repositório já está no projeto <b>{{ duplicate.nome }}</b>.
          Participe dele para alterar as configurações.</p>
        <div class="flex gap-2 flex-wrap">
          <button
            v-if="!duplicate.membro"
            type="button"
            class="btn"
            :disabled="isJoining"
            @click="joinDuplicate"
          >{{ isJoining ? 'Entrando…' : 'Participar deste projeto' }}</button>
          <RouterLink
            :to="`/projetos/${duplicate.projeto}`"
            class="btn secondary"
          >Abrir o projeto</RouterLink>
        </div>
      </div>
      <button type="submit" class="btn large" :disabled="isSubmitting">
        {{ isSubmitting ? 'Acessando o repositório…' : 'Testar este repositório' }}
      </button>
    </form>
    <section class="mt-6" aria-label="Preparar o projeto">
      <p class="title m-0">Ainda não tem cenários de carga?</p>
      <p class="small muted">Um agente de IA cria os cenários. Quando chegarem à branch padrão, o primeiro teste
        roda sozinho.</p>
      <ScenarioPrompt />
    </section>
  </div>
</template>
