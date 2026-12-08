import { ref } from 'vue';
import { ApiError, fetchJson } from './api';

export interface User {
  id: number;
  login: string;
  nome: string;
  papel: 'admin' | 'dev';
  ativo: boolean;
  pendente: boolean;
  mantenedor: boolean;
}

export const currentUser = ref<User | null>(null);

export async function fetchSession(): Promise<{ setupRequired: boolean }> {
  try {
    const res = await fetchJson<{ usuario: User | null; configurar: boolean }>('/api/auth/eu');
    currentUser.value = res.usuario;
    return { setupRequired: res.configurar };
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) {
      currentUser.value = null;
      return { setupRequired: false };
    }
    throw err;
  }
}
