<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { errorMessage, fetchJson, sendJson } from '../api';
import { currentUser, fetchSession } from '../auth';

interface DemoProfile {
  login: string;
  nome: string;
  descricao: string;
}

interface DemoInfo {
  ativo: boolean;
  perfis: DemoProfile[];
  projeto: string;
  referencia: string;
  recente: string;
}

const emit = defineEmits<{ switching: [active: boolean] }>();
const demo = ref<DemoInfo | null>(null);
const busy = ref(false);
const error = ref('');
const guideKey = 'lab-demo-guide';
const storedGuide = sessionStorage.getItem(guideKey);
const savedIndex = storedGuide === null ? -1 : Number(storedGuide);
const guideIndex = ref<number | null>(
  Number.isInteger(savedIndex) && savedIndex >= 0 && savedIndex < 5 ? savedIndex : null,
);

const relationships: Record<string, string> = {
  ana: 'Dona do projeto',
  bruno: 'Membro',
  carla: 'Desenvolvedora visitante',
  diego: 'Administrador',
  elisa: 'Mantenedora',
};

const steps = computed(() => {
  if (!demo.value) return [];
  const project = `/projetos/${encodeURIComponent(demo.value.projeto)}`;
  const configure = '/envios/demo-upload/configurar';
  const result = `/execucoes/${encodeURIComponent(demo.value.recente)}`;
  const comparison = `/comparar?${new URLSearchParams([
    ['id', demo.value.referencia],
    ['id', demo.value.recente],
  ])}`;
  return [
    {
      login: 'ana', title: 'Projeto e preparação', duration: '20 s', path: project,
      caption: 'Como dona, explore o projeto de exemplo, os membros e a montagem. Abra a configuração para ver ambiente, cenários e carga.',
      action: 'Ver configuração', actionPath: configure,
    },
    {
      login: 'bruno', title: 'Execução e monitor ao vivo', duration: '25 s', path: configure,
      caption: 'Como membro, inicie o teste pela configuração. A execução simulada é acelerada; acompanhe etapas e métricas no Monitor ao vivo.',
      action: 'Abrir monitor', actionPath: '/monitor',
    },
    {
      login: 'carla', title: 'Resultados e comparação', duration: '20 s', path: result,
      caption: 'Sem integrar o projeto, consulte os resultados compartilhados. Compare a referência com a versão melhorada para explicar latência, vazão e falhas.',
      action: 'Comparar resultados', actionPath: comparison,
    },
    {
      login: 'diego', title: 'Usuários e aprovação', duration: '15 s', path: '/usuarios',
      caption: 'Como administrador, gerencie contas e pedidos de acesso. Use Liberar para aprovar um pedido pendente.',
      action: 'Ver usuários', actionPath: '/usuarios',
    },
    {
      login: 'elisa', title: 'Manutenção do laboratório', duration: '10 s', path: '/relatos',
      caption: 'Como mantenedora, acompanhe os relatos da equipe e as opções de atualização. Conexões externas e operações reais ficam desativadas na demonstração.',
      action: 'Ver servidor', actionPath: '/servidor',
    },
  ];
});
const step = computed(() => steps.value[guideIndex.value ?? 0]);
const selectedProfile = computed(() => demo.value?.perfis.find((p) => p.login === currentUser.value?.login));

onMounted(async () => {
  try {
    const info = await fetchJson<DemoInfo>('/api/demo');
    if (info.ativo) demo.value = info;
  } catch {
    // Ordinary servers may not expose demo metadata; never show demo controls without it.
  }
});

function saveGuide(index: number | null) {
  guideIndex.value = index;
  if (index === null) sessionStorage.removeItem(guideKey);
  else sessionStorage.setItem(guideKey, String(index));
}

async function switchSession(login: string, path: string, index: number | null) {
  if (busy.value) return;
  busy.value = true;
  error.value = '';
  emit('switching', true);
  let changed = false;
  try {
    await sendJson('POST', '/api/demo/sessao', { login });
    changed = true;
    saveGuide(index);
    await fetchSession();
  } catch (err) {
    if (!changed) {
      error.value = `Não foi possível trocar de perfil: ${errorMessage(err)}`;
      busy.value = false;
      emit('switching', false);
      return;
    }
  }
  // Reload even if session refresh failed: no page or event stream from the old role survives.
  window.location.assign(path);
}

function openStep(index: number) {
  const target = steps.value[index];
  if (target) void switchSession(target.login, target.path, index);
}

function moveStep(offset: number) {
  if (guideIndex.value !== null) openStep(guideIndex.value + offset);
}

function selectProfile(event: Event) {
  const select = event.target as HTMLSelectElement;
  const login = select.value;
  select.value = currentUser.value?.login ?? '';
  const index = steps.value.findIndex((item) => item.login === login);
  const target = steps.value[index];
  if (target) void switchSession(login, target.path, guideIndex.value === null ? null : index);
}
</script>

<template>
  <aside v-if="demo" class="demo-bar" aria-label="Controles da demonstração" :aria-busy="busy">
    <div class="demo-bar__inner">
      <div class="demo-bar__controls">
        <strong class="demo-bar__label">Demonstração · dados simulados · testes em ~12 s</strong>
        <label class="demo-bar__profile">
          <span>Perfil</span>
          <select
            :value="currentUser?.login ?? ''"
            :disabled="busy"
            :title="selectedProfile?.descricao"
            @change="selectProfile"
          >
            <option v-if="!selectedProfile" value="" disabled>Escolha um perfil</option>
            <option v-for="profile in demo.perfis" :key="profile.login" :value="profile.login">
              {{ profile.nome }} · {{ relationships[profile.login] ?? profile.descricao }}
            </option>
          </select>
        </label>
        <button
          class="btn secondary small demo-bar__guide-toggle"
          type="button"
          :disabled="busy"
          :aria-expanded="guideIndex !== null"
          aria-controls="demo-guide"
          @click="guideIndex === null ? openStep(0) : saveGuide(null)"
        >{{ guideIndex === null ? 'Roteiro · ~90 s' : 'Ocultar roteiro' }}</button>
      </div>
      <p v-if="error" class="demo-bar__error" role="alert">{{ error }}</p>
      <div v-if="guideIndex !== null && step" id="demo-guide" class="demo-guide">
        <div class="demo-guide__caption" aria-live="polite">
          <strong>{{ guideIndex + 1 }}/5 · {{ step.title }} <span>· {{ step.duration }}</span></strong>
          <p>{{ step.caption }}</p>
        </div>
        <div class="demo-guide__actions">
          <RouterLink v-if="!busy" class="btn secondary small" :to="step.actionPath">{{ step.action }}</RouterLink>
          <button class="btn ghost small" type="button" :disabled="busy || guideIndex === 0" @click="moveStep(-1)">Anterior</button>
          <button v-if="guideIndex < 4" class="btn small" type="button" :disabled="busy" @click="moveStep(1)">Próximo perfil</button>
          <button v-else class="btn small" type="button" :disabled="busy" @click="saveGuide(null)">Concluir roteiro</button>
        </div>
      </div>
    </div>
  </aside>
</template>

<style scoped>
.demo-bar {
  border-bottom: 1px solid var(--border-strong);
  background: var(--card);
  color: var(--text);
  box-shadow: inset 0 3px 0 var(--accent);
}
.demo-bar__inner { max-width: 1600px; margin: 0 auto; padding: 10px 28px; }
.demo-bar__controls, .demo-bar__profile, .demo-guide__actions { display: flex; align-items: center; gap: 10px; }
.demo-bar__controls { flex-wrap: wrap; }
.demo-bar__label { color: var(--accent); font-size: 12px; white-space: nowrap; }
.demo-bar__profile { margin-left: auto; min-width: 0; color: var(--muted); font-size: 12px; }
.demo-bar__profile select { width: auto; max-width: 340px; min-width: 0; height: 30px; font-size: 12px; }
.demo-bar__guide-toggle { flex-shrink: 0; }
.demo-bar__error { margin: 8px 0 0; color: var(--critical-text); font-size: 13px; }
.demo-guide { display: flex; align-items: center; gap: 16px; margin-top: 10px; padding-top: 9px; border-top: 1px solid var(--border); }
.demo-guide__caption { flex: 1; min-width: 0; font-size: 12px; line-height: 1.5; }
.demo-guide__caption strong { font-weight: 600; }
.demo-guide__caption strong span { color: var(--muted); font-weight: 400; }
.demo-guide__caption p { margin: 3px 0 0; color: var(--muted); }
.demo-guide__actions { flex-shrink: 0; flex-wrap: wrap; }
@media (max-width: 1000px) {
  .demo-bar__inner { padding: 10px 16px; }
  .demo-guide { align-items: flex-start; flex-direction: column; gap: 8px; }
}
@media (max-width: 600px) {
  .demo-bar__controls { gap: 8px; }
  .demo-bar__label { flex-basis: 100%; }
  .demo-bar__profile { flex: 1; margin-left: 0; }
  .demo-bar__profile select { flex: 1; width: 0; }
  .demo-guide__actions { gap: 6px; }
}
</style>
