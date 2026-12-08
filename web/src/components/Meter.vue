<script setup lang="ts">
import { computed } from 'vue';

const props = withDefaults(
  defineProps<{
    value: number;
    max?: number;
    label?: string;
    unit?: string;
  }>(),
  {
    max: 100,
    label: 'Medidor',
    unit: '%',
  },
);

const limit = computed(() => (Number.isFinite(props.max) && props.max > 0 ? props.max : 100));
const clampedValue = computed(() =>
  Number.isFinite(props.value) ? Math.max(0, Math.min(limit.value, props.value)) : 0,
);
const percentage = computed(() => (clampedValue.value / limit.value) * 100);
const clipStyle = computed(() => ({ clipPath: `inset(0 ${100 - percentage.value}% 0 0)` }));
</script>

<template>
  <div
    class="meter"
    role="meter"
    :aria-label="label"
    :aria-valuemin="0"
    :aria-valuemax="limit"
    :aria-valuenow="clampedValue"
    :aria-valuetext="`${clampedValue}${unit}`"
  >
    <span class="meter__label">{{ label }}</span>
    <span class="meter__track" aria-hidden="true">
      <span class="meter__fill" :style="clipStyle" />
    </span>
    <span class="meter__value" aria-hidden="true">{{ clampedValue }}{{ unit }}</span>
  </div>
</template>
