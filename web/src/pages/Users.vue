<script setup lang="ts">
import { reactive, ref } from 'vue';
import Box from '../components/Box.vue';
import { sendJson, errorMessage, fetchJson } from '../api';
import { useShortcuts } from '../shortcuts';
import { currentUser, type User } from '../auth';

const users = ref<User[]>([]);
const tableEl = ref<HTMLElement | null>(null);
const error = ref('');
const formError = ref('');
const notice = ref('');
const isBusy = ref(false);
const editingId = ref<number | null>(null);
const showForm = ref(false);
const form = reactive({
  login: '',
  nome: '',
  senha: '',
  papel: 'dev' as 'dev' | 'admin',
  ativo: true,
  mantenedor: false,
});

async function loadUsers() {
  users.value = (await fetchJson<User[]>('/api/usuarios')) ?? [];
}

loadUsers().catch((err) => {
  error.value = errorMessage(err);
});

function openCreate() {
  editingId.value = null;
  formError.value = '';
  Object.assign(form, { login: '', nome: '', senha: '', papel: 'dev', ativo: true });
  showForm.value = true;
}

function openEdit(u: User) {
  editingId.value = u.id;
  formError.value = '';
  Object.assign(form, { login: u.login, nome: u.nome, senha: '', papel: u.papel, ativo: u.ativo, mantenedor: u.mantenedor });
  showForm.value = true;
}

async function saveUser() {
  formError.value = '';
  notice.value = '';
  isBusy.value = true;
  try {
    if (editingId.value === null) {
      await sendJson('POST', '/api/usuarios', {
        login: form.login,
        nome: form.nome,
        senha: form.senha,
        papel: form.papel,
      });
    } else {
      await sendJson('PUT', `/api/usuarios/${editingId.value}`, {
        nome: form.nome,
        papel: form.papel,
        ativo: form.ativo,
        mantenedor: form.mantenedor,
        nova_senha: form.senha,
      });
    }
    showForm.value = false;
    await loadUsers();
    notice.value = 'Usuário salvo.';
    const self = users.value.find((u) => u.id === currentUser.value?.id);
    if (self) currentUser.value = self;
  } catch (err) {
    formError.value = errorMessage(err);
  } finally {
    isBusy.value = false;
  }
}

async function deleteUser(u: User) {
  if (!confirm(`Remover o usuário ${u.nome} (${u.login})?`)) return;
  error.value = '';
  notice.value = '';
  isBusy.value = true;
  try {
    await sendJson('DELETE', `/api/usuarios/${u.id}`);
    await loadUsers();
    notice.value = 'Usuário removido.';
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    isBusy.value = false;
  }
}

async function approveUser(u: User) {
  error.value = '';
  notice.value = '';
  isBusy.value = true;
  try {
    await sendJson('PUT', `/api/usuarios/${u.id}`, { nome: u.nome, papel: u.papel, ativo: true, nova_senha: '' });
    await loadUsers();
    notice.value = `Acesso de ${u.nome} liberado.`;
  } catch (err) {
    error.value = errorMessage(err);
  } finally {
    isBusy.value = false;
  }
}

function moveRow(step: number) {
  const rows = Array.from(tableEl.value?.querySelectorAll<HTMLElement>('tr[data-row]') ?? []);
  if (!rows.length) return;
  const current = rows.indexOf(document.activeElement as HTMLElement);
  let idx = step > 0 ? 0 : rows.length - 1;
  if (current >= 0) {
    idx = Math.max(0, Math.min(rows.length - 1, current + step));
  }
  rows[idx]?.focus();
}

useShortcuts([
  { key: 'j', description: 'Próximo usuário', action: () => moveRow(1) },
  { key: 'k', description: 'Usuário anterior', action: () => moveRow(-1) },
]);
</script>

<template>
  <div class="page-header">
    <div>
      <h1>Usuários</h1>
      <p class="muted">Gerencie o acesso ao laboratório.</p>
    </div>
    <button class="btn" type="button" @click="openCreate">Criar usuário</button>
  </div>
  <p v-if="error" class="error" role="alert">{{ error }}</p>
  <p v-if="notice" class="info-box" role="status">{{ notice }}</p>
  <Box title="Contas locais">
    <p class="small">Use j/k para percorrer a tabela.</p>
    <div ref="tableEl" class="overflow-x-auto">
      <table>
        <thead>
          <tr>
            <th>Login</th>
            <th>Nome</th>
            <th>Papel</th>
            <th>Situação</th>
            <th>Ações</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="u in users"
            :key="u.id"
            tabindex="0"
            data-row
            class="[&_td]:align-middle"
            @keydown.enter.prevent="openEdit(u)"
          >
            <td>{{ u.login }}</td>
            <td>{{ u.nome }}</td>
            <td>{{ u.papel }}<span v-if="u.mantenedor" class="muted"> · mantenedor</span></td>
            <td>{{ u.pendente ? 'Aguardando liberação' : u.ativo ? 'Ativo' : 'Inativo' }}</td>
            <td>
              <template v-if="u.pendente">
                <button class="btn small" type="button" :disabled="isBusy" @click="approveUser(u)">Liberar</button> <button
                  class="btn small danger"
                  type="button"
                  :disabled="isBusy"
                  @click="deleteUser(u)"
                >Recusar</button>
              </template>
              <template v-else>
                <button class="btn small secondary" type="button" @click="openEdit(u)">Editar</button> <button
                  class="btn small danger"
                  type="button"
                  :disabled="isBusy"
                  @click="deleteUser(u)"
                >Remover</button>
              </template>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-if="!users.length">Nenhum usuário encontrado.</p>
  </Box>
  <Box v-if="showForm" :title="editingId === null ? 'Criar usuário' : 'Editar usuário'" class="mt-6">
    <form class="fields" @submit.prevent="saveUser">
      <div class="field-row">
        <div class="field">
          <label class="title" for="user-login">Login</label>
          <input id="user-login" v-model="form.login" type="text" :disabled="editingId !== null" required>
        </div>
        <div class="field">
          <label class="title" for="user-name">Nome</label>
          <input id="user-name" v-model="form.nome" type="text" required>
        </div>
      </div>
      <div class="field-row">
        <div class="field">
          <label class="title" for="user-role">Papel</label>
          <select id="user-role" v-model="form.papel">
            <option value="dev">Dev</option>
            <option value="admin">Admin</option>
          </select>
        </div>
        <div class="field">
          <label class="title" for="user-password">{{
            editingId === null ? 'Senha' : 'Redefinir senha (opcional)'
          }}</label>
          <input
            id="user-password"
            v-model="form.senha"
            type="password"
            autocomplete="new-password"
            minlength="8"
            :required="editingId === null"
          >
        </div>
      </div>
      <div v-if="editingId !== null" class="field">
        <label><input v-model="form.ativo" type="checkbox"> Conta ativa</label>
        <label>
          <input v-model="form.mantenedor" type="checkbox"> Mantenedor
          <span class="small">(recebe os relatos e conecta o GitHub; vale para admin ou dev)</span>
        </label>
      </div>
      <p v-if="formError" class="error" role="alert">{{ formError }}</p>
      <button class="btn" :disabled="isBusy">Salvar</button> <button
        class="btn secondary"
        type="button"
        @click="showForm = false"
      >Cancelar</button>
    </form>
  </Box>
</template>
