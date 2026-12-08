<script setup lang="ts">
import { statusLabel } from '../format';
import type { RunStatus } from '../types';

defineProps<{ status: RunStatus }>();
</script>

<template>
  <span class="run-status" :class="status">{{ statusLabel(status) }}</span>
</template>
