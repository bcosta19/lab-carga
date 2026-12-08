<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import { fetchJson, sendJson } from '../api';

interface Notification {
  id: number;
  tipo: string;
  titulo: string;
  link: string;
  criada_em: string;
  lida_em: string;
}

const router = useRouter();
const items = ref<Notification[]>([]);
const unread = ref(0);
const menu = ref<HTMLDetailsElement | null>(null);
let source: EventSource | null = null;

async function load() {
  try {
    const res = await fetchJson<{ itens: Notification[]; nao_lidas: number }>('/api/notificacoes');
    items.value = res.itens;
    unread.value = res.nao_lidas;
  } catch {
    // Session expiry is handled globally; the bell just stays as it was.
  }
}

onMounted(() => {
  load();
  // The server only says "something changed"; the list comes from the regular endpoint.
  source = new EventSource('/api/notificacoes/eventos');
  source.addEventListener('mudou', load);
});
onBeforeUnmount(() => source?.close());

// Inline SVG paths (24×24, stroke = currentColor) so icons follow the theme colors.
const icons: Record<string, string> = {
  pedido_acesso: 'M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8M19 8v6M22 11h-6',
  relato: 'M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z',
  relato_falhou: 'M12 9v4M12 17h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0',
  issue_fechada: 'M22 11.1V12a10 10 0 1 1-5.9-9.1M22 4 12 14l-3-3',
  issue_comentario: 'M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2zM8 9h8M8 13h5',
  teste_concluido: 'M20 6 9 17l-5-5',
  teste_falhou: 'M18 6 6 18M6 6l12 12',
  teste_cancelado: 'M6 6h12v12H6z',
  atualizacao: 'M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M7 10l5 5 5-5M12 15V3',
  atualizacao_falhou: 'M12 9v4M12 17h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0',
};
const tones: Record<string, string> = {
  relato_falhou: 'warn',
  teste_concluido: 'good',
  issue_fechada: 'good',
  teste_falhou: 'critical',
  atualizacao: 'good',
  atualizacao_falhou: 'warn',
};
const bellPath = 'M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9M10.3 21a1.94 1.94 0 0 0 3.4 0';

function timeAgo(iso: string) {
  const minutes = Math.round((Date.now() - new Date(iso).getTime()) / 60000);
  if (minutes < 1) return 'agora';
  if (minutes < 60) return `há ${minutes} min`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `há ${hours} h`;
  return new Date(iso).toLocaleDateString('pt-BR');
}

async function open(n: Notification) {
  if (menu.value) menu.value.open = false;
  if (!n.lida_em) {
    await sendJson('POST', '/api/notificacoes/lidas', { id: n.id }).catch(() => undefined);
    await load();
  }
  if (!n.link) return;
  if (n.link.startsWith('/')) await router.push(n.link);
  else window.open(n.link, '_blank', 'noopener');
}

async function markAll() {
  await sendJson('POST', '/api/notificacoes/lidas', {}).catch(() => undefined);
  await load();
}
</script>

<template>
  <details ref="menu" class="dropdown-menu notification-menu">
    <summary :aria-label="unread ? `${unread} notificações não lidas` : 'Notificações'">
      <svg class="icon" viewBox="0 0 24 24" aria-hidden="true"><path :d="bellPath" /></svg>
      <span v-if="unread" class="news-badge">{{ unread > 99 ? '99+' : unread }}</span>
    </summary>
    <div class="dropdown-list notification-list">
      <div class="notification-head">
        <strong>Notificações</strong>
        <button v-if="unread" type="button" class="link-button" @click="markAll">Marcar todas como lidas</button>
      </div>
      <p v-if="!items.length" class="muted small m-0 p-3">Nada por aqui.</p>
      <button
        v-for="n in items"
        :key="n.id"
        type="button"
        class="notification-item"
        :class="{ unread: !n.lida_em }"
        @click="open(n)"
      >
        <svg class="icon notification-icon" :class="tones[n.tipo]" viewBox="0 0 24 24" aria-hidden="true">
          <path :d="icons[n.tipo] ?? icons.relato" />
        </svg>
        <span class="notification-text">
          {{ n.titulo }}
          <small class="muted">{{ timeAgo(n.criada_em) }}</small>
        </span>
      </button>
    </div>
  </details>
</template>

<style scoped>
.notification-menu { flex-shrink: 0; }
.notification-menu summary { position: relative; display: inline-flex; align-items: center; padding: 0 7px; color: var(--muted); }
/* Count sits on the icon so the bell takes little room in the header. */
.notification-menu summary .news-badge {
  position: absolute; top: -3px; right: -5px; margin: 0; padding: 0 4px; min-width: 15px;
  text-align: center; background: var(--accent); color: var(--card); font-size: 9.5px; line-height: 15px;
}
.notification-menu summary::after { display: none; }
.notification-menu summary:hover, .notification-menu[open] summary { color: var(--text); }
.notification-list {
  width: min(360px, 90vw); max-height: 420px; overflow-y: auto; padding: 0; display: block;
  font: 450 13px/1.35 var(--font); white-space: normal; color: var(--text);
}
.notification-head {
  display: flex; justify-content: space-between; align-items: center; gap: 8px;
  padding: 10px 12px; border-bottom: 1px solid var(--border);
}
.link-button { background: none; border: 0; padding: 0; color: var(--accent); font: inherit; font-size: 12.5px; cursor: pointer; }
.notification-item {
  display: flex; gap: 10px; width: 100%; padding: 10px 12px; border: 0; border-bottom: 1px solid var(--border);
  border-radius: 0; background: none; color: var(--text); font: 450 13px/1.35 var(--font); text-align: left; cursor: pointer;
}
.notification-item:hover { background: var(--neutral); }
.notification-item.unread { background: color-mix(in oklab, var(--accent) 8%, transparent); }
.notification-item.unread .notification-text { font-weight: 600; }
.notification-text { display: grid; gap: 2px; font-size: 13px; line-height: 1.35; }
.notification-text small { font-weight: 400; font-size: 11.5px; }
.icon {
  width: 16px; height: 16px; flex: none; fill: none; stroke: currentColor;
  stroke-width: 2; stroke-linecap: round; stroke-linejoin: round;
}
.notification-icon { margin-top: 1px; color: var(--muted); }
.notification-icon.good { color: var(--good); }
.notification-icon.warn { color: var(--warn); }
.notification-icon.critical { color: var(--critical); }
</style>
