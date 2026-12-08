<script setup lang="ts">
import FieldError from './FieldError.vue';
import Tooltip from './Tooltip.vue';
import type { RunFieldErrors } from '../runErrors';
import type { TargetsForm } from '../targets';

// "Metas" section: general p95, errors, checks, maximum time and targets per kind of access.
const props = defineProps<{ form: TargetsForm; errors?: RunFieldErrors }>();

const addGroup = () => props.form.targetGroups.push({ nome: '', prefixo: '', p95: '' });
const removeGroup = (i: number) => props.form.targetGroups.splice(i, 1);
</script>

<template>
  <fieldset>
    <legend>Metas</legend>
    <p class="help mt-0">O relatório marca o que cumpre as metas; a capacidade é o maior nível que cumpre
      todas.</p>
    <FieldError :message="errors?.targets" />
    <div class="field-row">
      <div class="field">
        <label class="title" for="meta_p95">Tempo de resposta (p95), em ms <Tooltip metric="p95" /></label>
        <input id="meta_p95" v-model="form.targetP95" type="number" name="meta_p95" min="1">
        <div class="help">95% das requisições devem terminar em até este tempo<template v-if="form.targetGroups.length">
          (as que não estão em nenhum grupo abaixo)</template>.</div>
      </div>
      <div class="field">
        <label class="title" for="meta_max">Nenhum acesso acima de (ms) <Tooltip metric="maximo" /></label>
        <input id="meta_max" v-model="form.targetMax" type="number" name="meta_max" min="0" placeholder="sem limite">
        <div class="help">Vazio: sem limite. Ex.: 10000 para que ninguém espere mais de 10 s.</div>
      </div>
      <div class="field">
        <label class="title" for="meta_erros">Erros aceitos (%) <Tooltip metric="erros" /></label>
        <input id="meta_erros" v-model="form.targetErrors" type="text" name="meta_erros">
      </div>
      <div class="field">
        <label class="title" for="meta_checks">Verificações ok, no mínimo (%)
          <Tooltip metric="verificacoes" /></label>
        <input id="meta_checks" v-model="form.targetChecks" type="text" name="meta_checks">
      </div>
    </div>
    <div id="grupos-metas" class="field">
      <label class="title">Metas por tipo de acesso</label>
      <FieldError :message="errors?.targetGroups" />
      <div v-for="(g, i) in form.targetGroups" :key="i" class="flex flex-wrap items-center gap-2 mb-2">
        <input v-model="g.nome" type="text" :name="`grupo_nome_${i}`" placeholder="Etapas do formulário" class="!w-56" aria-label="Nome do grupo">
        <input v-model="g.prefixo" type="text" :name="`grupo_prefixo_${i}`" placeholder="POST /inscricao" class="!w-56" aria-label="Início do nome das requisições">
        <input v-model="g.p95" type="number" min="1" :name="`grupo_p95_${i}`" placeholder="3000" class="!w-28" aria-label="p95 do grupo em ms">
        <span class="small muted">ms</span>
        <button type="button" class="btn ghost small" @click="removeGroup(i)">Remover</button>
      </div>
      <button type="button" class="btn secondary small" @click="addGroup">+ Adicionar meta por tipo de acesso</button>
      <div class="help">Vale para requisições cujo nome (método e caminho) começa com o texto, ex.:
        <code>POST /inscricao</code> até 3 s. A meta geral passa a valer só para as demais.</div>
    </div>
    <div class="field">
      <label class="title" for="pico_producao">Pico real em produção</label>
      <input id="pico_producao" v-model="form.productionPeak" type="text" name="pico_producao" maxlength="200"
        placeholder="ex.: 300 logins/min às 8h no 1º dia de matrícula">
      <div class="help">Opcional. Contexto para o relatório e para o agente que vai investigar; não é uma meta
        avaliada.</div>
    </div>
  </fieldset>
</template>
