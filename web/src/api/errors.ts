export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public body?: Record<string, unknown>,
  ) {
    super(message)
  }
}

export async function readError(res: Response): Promise<ApiError> {
  let body: Record<string, unknown> | undefined
  try {
    body = (await res.json()) as Record<string, unknown>
  } catch {
    /* not JSON */
  }
  const code = typeof body?.code === 'string' ? body.code : 'http_' + res.status
  const message = typeof body?.message === 'string' ? body.message : `Request failed (${res.status})`
  return new ApiError(res.status, code, message, body)
}

const FRIENDLY: Record<string, string> = {
  storage_unavailable: 'The storage drive is unavailable. Try again later.',
  insufficient_storage: 'Not enough free space on the server.',
  file_too_large: 'That file is too large (limit is 5 GB).',
  rate_limited: 'Too many attempts. Wait a minute and try again.',
  network: 'Network error. Check your connection.',
}

export function friendlyMessage(e: unknown): string {
  if (e instanceof ApiError) return FRIENDLY[e.code] ?? e.message
  if (e instanceof Error) return e.message
  return 'Something went wrong.'
}
