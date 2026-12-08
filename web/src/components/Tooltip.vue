<script setup lang="ts">
import { computed, inject, onMounted, onUnmounted, ref, useId } from 'vue';
import { metricsCatalog, type MetricId } from '../metrics';

const props = defineProps<{ metric: MetricId }>();
const isStandalone = inject('standaloneReport', false);
const bubbleId = useId();
const item = computed(() => metricsCatalog[props.metric]);
const isOpen = ref(false);
const rootEl = ref<HTMLElement | null>(null);
const position = ref({ left: '0px', top: '0px', width: '280px' });
let closeTimer: number | undefined;

function open() {
  clearTimeout(closeTimer);
  const rect = rootEl.value?.getBoundingClientRect();
  if (!rect) return;
  const width = Math.min(280, window.innerWidth - 24);
  const center = rect.left + rect.width / 2;
  position.value = {
    left: `${Math.max(12, Math.min(center - width / 2, window.innerWidth - width - 12))}px`,
    top: `${rect.bottom + 6}px`,
    width: `${width}px`,
  };
  isOpen.value = true;
}

function close() {
  clearTimeout(closeTimer);
  isOpen.value = false;
}

function onMouseLeave() {
  closeTimer = window.setTimeout(close, 150);
}

function onFocusOut(ev: FocusEvent) {
  if (!rootEl.value?.contains(ev.relatedTarget as Node | null)) close();
}

onMounted(() => {
  window.addEventListener('scroll', close, true);
  window.addEventListener('resize', close);
});

onUnmounted(() => {
  close();
  window.removeEventListener('scroll', close, true);
  window.removeEventListener('resize', close);
});
</script>

<template>
  <span
    ref="rootEl"
    class="tooltip"
    @mouseenter="open"
    @mouseleave="onMouseLeave"
    @focusin="open"
    @focusout="onFocusOut"
    @keydown.esc.stop="close"
  >
    <button
      type="button"
      :aria-label="`O que é ${item.name}?`"
      :aria-expanded="isOpen"
      :aria-describedby="isOpen ? bubbleId : undefined"
      @click.stop.prevent="open"
    >?</button>
    <span
      v-show="isOpen"
      :id="bubbleId"
      class="tooltip-bubble"
      :style="position"
      role="tooltip"
      @mouseenter="open"
    >
      <b>{{ item.name }}</b>{{ item.short }}
      <template v-if="!isStandalone"> <a :href="`/metricas#${item.id}`" @click.stop>Saiba mais</a></template>
    </span>
  </span>
</template>
