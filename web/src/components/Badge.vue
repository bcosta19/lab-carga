<script setup lang="ts">
import { levelIcon, levelLabel } from '../format';
import type { Level } from '../types';

defineProps<{ level: Level; iconOnly?: boolean }>();
</script>

<template>
  <span v-if="iconOnly" class="badge" :class="level" :title="levelLabel(level)"><i>{{ levelIcon(level) }}</i></span>
  <span v-else class="badge" :class="level"><i>{{ levelIcon(level) }}</i>{{ levelLabel(level) }}</span>
</template>
