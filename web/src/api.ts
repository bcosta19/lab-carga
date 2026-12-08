export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly body?: unknown,
  ) {
    super(message);
  }
}

export function notifySessionExpired() {
  window.dispatchEvent(new Event('lab-session-expired'));
}

const authRoutes = ['/api/auth/eu', '/api/auth/entrar', '/api/auth/configurar', '/api/auth/solicitar'];

async function parseResponse<T>(res: Response, url: string): Promise<T> {
  if (res.status === 401 && !authRoutes.includes(url)) notifySessionExpired();
  if (res.status === 204) return undefined as T;
  const contentType = res.headers.get('Content-Type') ?? '';
  const body = contentType.includes('application/json') ? await res.json() : await res.text();
  if (!res.ok) {
    const hasError = typeof body === 'object' && body && 'erro' in body;
    const msg = hasError ? String(body.erro) : String(body || res.statusText);
    throw new ApiError(msg, res.status, body);
  }
  return body as T;
}

export async function fetchJson<T>(url: string): Promise<T> {
  return parseResponse<T>(await fetch(url, { headers: { Accept: 'application/json' } }), url);
}

export async function sendJson<T = void>(
  method: 'POST' | 'PUT' | 'DELETE',
  url: string,
  body?: unknown,
): Promise<T> {
  const res = await fetch(url, {
    method,
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  return parseResponse<T>(res, url);
}

export async function sendForm<T>(url: string, data: FormData): Promise<T> {
  return parseResponse<T>(await fetch(url, { method: 'POST', body: data }), url);
}

export const errorMessage = (err: unknown) => (err instanceof Error ? err.message : String(err));
