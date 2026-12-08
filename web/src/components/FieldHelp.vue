<script setup lang="ts">
// Field explanation: what it is, how it changes the result and where to read more.
defineProps<{ what?: string; impact?: string; href?: string }>();
</script>

<template>
  <div class="help">
    {{ what }}<template v-if="impact">
      {{ ' ' }}<span class="text-muted">No resultado: {{ impact }}</span></template>
    <slot />
    <template v-if="href">
      {{ ' ' }}<a :href="href" target="_blank" rel="noopener noreferrer">Referência ↗</a></template>
  </div>
</template>
