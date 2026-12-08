<script setup lang="ts">
defineProps<{ message?: string }>();
</script>

<template>
  <p v-if="message" data-field-error class="text-critical-text text-[13px] my-1" role="alert">{{ message }}</p>
</template>
