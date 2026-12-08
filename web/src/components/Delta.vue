<script setup lang="ts">
import { computed } from 'vue';
import { formatDelta } from '../format';

const props = defineProps<{ a: number; b: number; lowerIsBetter: boolean }>();
const diff = computed(() => formatDelta(props.a, props.b, props.lowerIsBetter));
</script>

<template>
  <span v-if="diff" class="delta" :class="diff.className">{{ diff.text }}</span>
</template>
