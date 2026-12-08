<script setup lang="ts">
import { computed, ref } from 'vue';
import hljs from 'highlight.js/lib/core';
import bash from 'highlight.js/lib/languages/bash';
import javascript from 'highlight.js/lib/languages/javascript';
import json from 'highlight.js/lib/languages/json';
import markdown from 'highlight.js/lib/languages/markdown';
import php from 'highlight.js/lib/languages/php';
import yaml from 'highlight.js/lib/languages/yaml';

hljs.registerLanguage('bash', bash);
hljs.registerLanguage('javascript', javascript);
hljs.registerLanguage('json', json);
hljs.registerLanguage('markdown', markdown);
hljs.registerLanguage('php', php);
hljs.registerLanguage('yaml', yaml);

export type CodeLanguage = 'bash' | 'javascript' | 'json' | 'markdown' | 'php' | 'yaml';

const props = withDefaults(
  defineProps<{ code: string; language: CodeLanguage; title?: string; maxHeight?: string }>(),
  { title: '', maxHeight: '440px' },
);

const labels: Record<CodeLanguage, string> = {
  bash: 'terminal',
  javascript: 'JavaScript',
  json: 'JSON',
  markdown: 'Markdown',
  php: 'PHP',
  yaml: 'YAML',
};

// highlight.js escapes the source, so v-html only renders its own spans.
const html = computed(() => hljs.highlight(props.code.replace(/\n+$/, ''), { language: props.language }).value);
const copied = ref(false);

// The panel usually runs over plain HTTP on the LAN, where navigator.clipboard is unavailable.
async function copy() {
  try {
    await navigator.clipboard.writeText(props.code);
  } catch {
    const area = document.createElement('textarea');
    area.value = props.code;
    area.style.position = 'fixed';
    area.style.opacity = '0';
    document.body.appendChild(area);
    area.select();
    document.execCommand('copy');
    area.remove();
  }
  copied.value = true;
  setTimeout(() => (copied.value = false), 1500);
}
</script>

<template>
  <figure class="code-block">
    <figcaption>
      <span>{{ title || labels[language] }}</span>
      <button type="button" class="code-block__copy" @click="copy">{{ copied ? 'Copiado' : 'Copiar' }}</button>
    </figcaption>
    <pre :style="{ maxHeight }"><code class="hljs" v-html="html"></code></pre>
  </figure>
</template>

<style scoped>
.code-block {
  margin: 0 0 14px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow: hidden;
  background: color-mix(in oklab, var(--bg) 70%, var(--card));
}
figcaption {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 6px 10px 6px 14px;
  border-bottom: 1px solid var(--border);
  font: 500 11.5px/1 var(--font-mono);
  color: var(--muted);
  text-transform: lowercase;
}
.code-block__copy {
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--card);
  color: var(--text);
  font: inherit;
  padding: 4px 8px;
  cursor: pointer;
}
pre {
  margin: 0;
  border: 0;
  border-radius: 0;
  white-space: pre;
  word-break: normal;
}
/* Token colors follow the panel theme. */
pre :deep(.hljs-comment),
pre :deep(.hljs-quote) { color: var(--faint); font-style: italic; }
pre :deep(.hljs-keyword),
pre :deep(.hljs-selector-tag),
pre :deep(.hljs-built_in) { color: var(--accent); }
pre :deep(.hljs-string),
pre :deep(.hljs-attr + .hljs-string) { color: var(--good-text); }
pre :deep(.hljs-number),
pre :deep(.hljs-literal) { color: var(--warn-text, var(--warn)); }
pre :deep(.hljs-attr),
pre :deep(.hljs-variable),
pre :deep(.hljs-template-variable),
pre :deep(.hljs-property) { color: var(--info-text, var(--accent)); }
pre :deep(.hljs-title),
pre :deep(.hljs-section) { color: var(--text); font-weight: 600; }
pre :deep(.hljs-meta),
pre :deep(.hljs-symbol) { color: var(--muted); }
pre :deep(.hljs-code) { color: var(--good-text); }
pre :deep(.hljs-bullet) { color: var(--accent); }
pre :deep(.hljs-strong) { font-weight: 700; }
pre :deep(.hljs-emphasis) { font-style: italic; }
</style>
