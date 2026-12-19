import { ApiError, readError } from './errors'

export const CSRF_HEADERS = { 'X-Cubby-CSRF': '1' } as const

let onUnauthorized: () => void = () => {}
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn
}
export function notifyUnauthorized() {
  onUnauthorized()
}

export async function api<T>(path: string, init: { method?: string; body?: unknown } = {}): Promise<T> {
  const method = init.method ?? 'GET'
  const headers: Record<string, string> = {}
  if (method !== 'GET') Object.assign(headers, CSRF_HEADERS)
  if (init.body !== undefined) headers['Content-Type'] = 'application/json'
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers,
      credentials: 'same-origin',
      body: init.body !== undefined ? JSON.stringify(init.body) : undefined,
    })
  } catch {
    throw new ApiError(0, 'network', 'Network error')
  }
  if (!res.ok) {
    const err = await readError(res)
    if (res.status === 401 && path !== '/api/auth/login') onUnauthorized()
    throw err
  }
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}
