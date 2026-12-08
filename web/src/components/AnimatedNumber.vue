<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';

const props = withDefaults(
  defineProps<{
    value: number;
    decimals?: number;
    duration?: number;
    suffix?: string;
  }>(),
  {
    decimals: 0,
    duration: 200,
    suffix: '',
  },
);

const displayed = ref(Number.isFinite(props.value) ? props.value : 0);
const formattedText = computed(() => {
  const digits = Number.isFinite(props.decimals)
    ? Math.max(0, Math.min(20, Math.floor(props.decimals)))
    : 0;
  const formatted = displayed.value.toLocaleString('pt-BR', {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  });
  return formatted + props.suffix;
});

let frameId = 0;
let reducedMotionQuery: MediaQueryList | undefined;

function updateValue() {
  cancelAnimationFrame(frameId);
  const target = Number.isFinite(props.value) ? props.value : 0;
  const duration = Number.isFinite(props.duration) ? Math.min(200, props.duration) : 0;
  if (reducedMotionQuery?.matches || duration <= 0) {
    displayed.value = target;
    return;
  }
  const start = displayed.value;
  let startTime: number | undefined;
  const animate = (timestamp: number) => {
    startTime ??= timestamp;
    const progress = Math.min(1, (timestamp - startTime) / duration);
    displayed.value = start + (target - start) * (1 - (1 - progress) ** 3);
    if (progress < 1) frameId = requestAnimationFrame(animate);
  };
  frameId = requestAnimationFrame(animate);
}

function onMotionPreferenceChange() {
  if (reducedMotionQuery?.matches) {
    cancelAnimationFrame(frameId);
    displayed.value = Number.isFinite(props.value) ? props.value : 0;
  }
}

onMounted(() => {
  reducedMotionQuery = window.matchMedia('(prefers-reduced-motion: reduce)');
  reducedMotionQuery.addEventListener('change', onMotionPreferenceChange);
});

watch(() => props.value, updateValue);

onBeforeUnmount(() => {
  cancelAnimationFrame(frameId);
  reducedMotionQuery?.removeEventListener('change', onMotionPreferenceChange);
});
</script>

<template><span class="tabular-nums">{{ formattedText }}</span></template>
