<script setup lang="ts">
import { ref } from 'vue';
import Box from '../components/Box.vue';
import { sendJson, errorMessage, fetchJson } from '../api';
import { currentUser } from '../auth';

interface SshKey {
  id: number;
  nome: string;
  chave: string;
  impressao: string;
  criada_em: string;
}

const keys = ref<SshKey[]>([]);
const currentPassword = ref('');
const newPassword = ref('');
const keyName = ref('');
const publicKey = ref('');
const passwordError = ref('');
const passwordNotice = ref('');
const keysError = ref('');
const keysNotice = ref('');
const isBusy = ref(false);

async function loadKeys() {
  keys.value = (await fetchJson<SshKey[]>('/api/eu/chaves')) ?? [];
}

loadKeys().catch((err) => {
  keysError.value = errorMessage(err);
});

async function runAction(
  errorTarget: { value: string },
  noticeTarget: { value: string },
  fn: () => Promise<void>,
) {
  errorTarget.value = '';
  noticeTarget.value = '';
  isBusy.value = true;
  try {
    await fn();
  } catch (err) {
    errorTarget.value = errorMessage(err);
  } finally {
    isBusy.value = false;
  }
}

function changePassword() {
  return runAction(passwordError, passwordNotice, async () => {
    await sendJson('POST', '/api/auth/senha', {
      atual: currentPassword.value,
      nova: newPassword.value,
    });
    currentPassword.value = '';
    newPassword.value = '';
    passwordNotice.value = 'Senha alterada. As outras sessões foram encerradas.';
  });
}

function addKey() {
  return runAction(keysError, keysNotice, async () => {
    await sendJson('POST', '/api/eu/chaves', { nome: keyName.value, chave: publicKey.value });
    keyName.value = '';
    publicKey.value = '';
    await loadKeys();
    keysNotice.value = 'Chave adicionada.';
  });
}

function removeKey(item: SshKey) {
  if (!confirm(`Remover a chave ${item.nome}?`)) return;
  return runAction(keysError, keysNotice, async () => {
    await sendJson('DELETE', `/api/eu/chaves/${item.id}`);
    await loadKeys();
    keysNotice.value = 'Chave removida.';
  });
}
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Minha conta</h1>
      <p class="muted">{{ currentUser?.nome }} · {{ currentUser?.login }}</p>
    </div>
  </div>
  <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,360px),1fr))] gap-4">
    <Box title="Trocar senha">
      <form class="fields" @submit.prevent="changePassword">
        <div class="field">
          <label class="title" for="current-password">Senha atual</label>
          <input
            id="current-password"
            v-model="currentPassword"
            type="password"
            autocomplete="current-password"
            required
          >
        </div>
        <div class="field">
          <label class="title" for="new-password">Nova senha</label>
          <input
            id="new-password"
            v-model="newPassword"
            type="password"
            autocomplete="new-password"
            minlength="8"
            aria-describedby="new-password-help"
            required
          >
          <div id="new-password-help" class="help">Mínimo de 8 caracteres.</div>
        </div>
        <p v-if="passwordError" class="error" role="alert">{{ passwordError }}</p>
        <p v-if="passwordNotice" class="info-box" role="status">{{ passwordNotice }}</p>
        <button class="btn" :disabled="isBusy">Alterar senha</button>
      </form>
    </Box>
    <Box title="Chaves SSH">
      <p class="small">Cadastre sua chave pública para acessar o monitor por SSH.</p>
      <p v-if="keysError" class="error" role="alert">{{ keysError }}</p>
      <p v-if="keysNotice" class="info-box" role="status">{{ keysNotice }}</p>
      <ul v-if="keys.length" class="list-none m-0 mb-4 p-0">
        <li
          v-for="item in keys"
          :key="item.id"
          class="flex justify-between items-center gap-4 py-2.5 border-b border-border"
        >
          <div>
            <b>{{ item.nome }}</b><br>
            <code class="wrap-anywhere">{{ item.impressao }}</code>
          </div>
          <button
            type="button"
            class="btn small danger"
            :disabled="isBusy"
            @click="removeKey(item)"
          >Remover</button>
        </li>
      </ul>
      <p v-else class="small">Nenhuma chave cadastrada.</p>
      <form class="fields" @submit.prevent="addKey">
        <div class="field">
          <label class="title" for="key-name">Nome da chave</label>
          <input id="key-name" v-model="keyName" type="text" required>
        </div>
        <div class="field">
          <label class="title" for="public-key">Chave pública</label>
          <textarea
            id="public-key"
            v-model="publicKey"
            rows="3"
            required
            placeholder="ssh-ed25519 …"
          ></textarea>
        </div>
        <button class="btn" :disabled="isBusy">Adicionar chave</button>
      </form>
    </Box>
  </div>
</template>
