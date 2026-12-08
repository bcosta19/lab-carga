<script setup lang="ts">
import { computed } from 'vue';

const props = defineProps<{ title?: string; shortcut?: string | number }>();
const indexLabel = computed(() => String(props.shortcut).padStart(2, '0'));
</script>

<template>
  <section class="box">
    <header v-if="title || $slots.actions" class="box__header">
      <h2 v-if="title">
        <span v-if="shortcut !== undefined" class="box__index">{{ indexLabel }}</span>{{ title }}
      </h2>
      <div v-if="$slots.actions" class="box__actions"><slot name="actions" /></div>
    </header>
    <div class="box__body"><slot /></div>
  </section>
</template>

<style scoped>
.box {
  position: relative;
  min-width: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius);
  background: var(--card);
  color: var(--text);
}
.box__header {
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 40px;
  padding: 10px 16px 0;
}
.box__header h2 {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  color: var(--muted);
  font: 500 11px/1.4 var(--font-mono);
  text-transform: uppercase;
  letter-spacing: .08em;
}
.box__header h2::before {
  content: '';
  flex: none;
  width: 5px;
  height: 5px;
  background: var(--accent);
}
.box__index { color: var(--faint); }
.box__actions { margin-left: auto; }
.box__body {
  min-width: 0;
  padding: 12px 16px 16px;
}
.box__header + .box__body { padding-top: 8px; }
</style>
