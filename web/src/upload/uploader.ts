import { CSRF_HEADERS } from '../api/client'
import { ApiError, readError } from '../api/errors'
import type { ApiNode, OnConflict } from '../api/types'

export type ConflictChoice = 'replace' | 'keep_both' | 'cancel'

export interface UploadDeps {
  fetch: typeof fetch
  sha256Hex: (b: Blob) => Promise<string>
  sleep: (ms: number) => Promise<void>
}

export interface UploadSource {
  name: string
  size: number
  slice(start: number, end: number): Blob
}

export interface UploadParams {
  file: UploadSource
  parentId: string
  resolveConflict: (existing: ApiNode) => Promise<ConflictChoice>
  onProgress?: (loadedBytes: number) => void
  onUploadId?: (id: string) => void
  signal?: AbortSignal
  /** Resume a previous upload (GET status, skip received parts). */
  resumeUploadId?: string
  concurrency?: number
  retries?: number
  baseDelayMs?: number
}

export class UploadCanceled extends Error {
  constructor() {
    super('Upload canceled')
    this.name = 'UploadCanceled'
  }
}

interface UploadStatus {
  upload_id: string
  part_size: number
  part_count: number
  status: string
  received_parts: number[]
}

export function partCountFor(size: number, partSize: number): number {
  return Math.ceil(size / partSize)
}

/** [start, end) byte range of 0-based part n. */
export function partRange(size: number, partSize: number, n: number): [number, number] {
  const start = n * partSize
  return [start, Math.min(size, start + partSize)]
}

export const realDeps: UploadDeps = {
  fetch: (...a) => fetch(...a),
  sleep: (ms) => new Promise((r) => setTimeout(r, ms)),
  sha256Hex: async (b) => {
    const d = await crypto.subtle.digest('SHA-256', await b.arrayBuffer())
    return Array.from(new Uint8Array(d), (x) => x.toString(16).padStart(2, '0')).join('')
  },
}

function isRetryable(e: unknown): boolean {
  if (e instanceof UploadCanceled) return false
  if (e instanceof ApiError) return e.status === 0 || e.status >= 500 || [408, 422, 429].includes(e.status)
  return true
}

export async function uploadFile(deps: UploadDeps, p: UploadParams): Promise<ApiNode> {
  const { file } = p
  const concurrency = p.concurrency ?? 4
  const retries = p.retries ?? 3
  const baseDelay = p.baseDelayMs ?? 500

  const inner = new AbortController()
  const onOuterAbort = () => inner.abort()
  if (p.signal?.aborted) throw new UploadCanceled()
  p.signal?.addEventListener('abort', onOuterAbort)
  const canceled = () => p.signal?.aborted === true

  async function call(path: string, init: RequestInit = {}): Promise<Response> {
    const method = init.method ?? 'GET'
    let res: Response
    try {
      res = await deps.fetch(path, {
        credentials: 'same-origin',
        ...init,
        signal: inner.signal,
        headers: { ...(method !== 'GET' ? CSRF_HEADERS : {}), ...(init.headers as Record<string, string>) },
      })
    } catch (e) {
      if (canceled()) throw new UploadCanceled()
      if (inner.signal.aborted) throw e
      throw new ApiError(0, 'network', 'Network error')
    }
    return res
  }
  async function json<T>(path: string, init?: RequestInit): Promise<T> {
    const res = await call(path, init)
    if (!res.ok) throw await readError(res)
    return (await res.json()) as T
  }

  let uploadId: string | undefined
  try {
    let partSize = 0
    let partCount = 0
    const received = new Set<number>()

    if (p.resumeUploadId) {
      const res = await call(`/api/uploads/${p.resumeUploadId}`)
      if (res.ok) {
        const st = (await res.json()) as UploadStatus
        if (st.status === 'open' || st.status === 'completing') {
          uploadId = p.resumeUploadId
          partSize = st.part_size
          partCount = st.part_count
          st.received_parts.forEach((n) => received.add(n))
        }
      } else if (res.status !== 404) {
        throw await readError(res)
      }
    }

    if (!uploadId) {
      let onConflict: OnConflict = 'fail'
      for (let attempt = 0; attempt < 3 && !uploadId; attempt++) {
        const res = await call('/api/uploads', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ parent_id: p.parentId, name: file.name, size: file.size, on_conflict: onConflict }),
        })
        if (res.ok) {
          const init = (await res.json()) as { upload_id: string; part_size: number; part_count: number }
          uploadId = init.upload_id
          partSize = init.part_size
          partCount = init.part_count
        } else {
          const err = await readError(res)
          if (err.status === 409 && err.code === 'name_conflict' && onConflict === 'fail') {
            const choice = await p.resolveConflict(err.body?.existing as ApiNode)
            if (choice === 'cancel') throw new UploadCanceled()
            onConflict = choice
          } else throw err
        }
      }
      if (!uploadId) throw new ApiError(409, 'name_conflict', 'A file with that name already exists')
    }
    p.onUploadId?.(uploadId)
    const id = uploadId

    let loaded = 0
    for (const n of received) {
      const [s, e] = partRange(file.size, partSize, n)
      loaded += e - s
    }
    p.onProgress?.(loaded)

    const todo: number[] = []
    for (let n = 0; n < partCount; n++) if (!received.has(n)) todo.push(n)

    async function sendPart(n: number) {
      const [s, e] = partRange(file.size, partSize, n)
      const blob = file.slice(s, e)
      const hash = await deps.sha256Hex(blob)
      for (let attempt = 0; ; attempt++) {
        try {
          const res = await call(`/api/uploads/${id}/parts/${n}`, {
            method: 'PUT',
            headers: { 'X-Part-SHA256': hash, 'Content-Type': 'application/octet-stream' },
            body: blob,
          })
          if (!res.ok) throw await readError(res)
          break
        } catch (err) {
          if (canceled() || inner.signal.aborted || !isRetryable(err) || attempt >= retries) throw err
          await deps.sleep(baseDelay * 2 ** attempt)
          if (canceled()) throw new UploadCanceled()
        }
      }
      loaded += e - s
      p.onProgress?.(loaded)
    }

    let failure: unknown
    const worker = async () => {
      while (!failure && todo.length) {
        const n = todo.shift()!
        try {
          await sendPart(n)
        } catch (e) {
          failure ??= e
          inner.abort()
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(concurrency, todo.length) }, worker))
    if (canceled()) throw new UploadCanceled()
    if (failure) throw failure

    const node = await json<ApiNode | { node: ApiNode }>(`/api/uploads/${id}/complete`, { method: 'POST' })
    return 'node' in node ? node.node : node
  } catch (e) {
    if (canceled() || e instanceof UploadCanceled) {
      if (uploadId) {
        // best-effort abort on the server
        void deps
          .fetch(`/api/uploads/${uploadId}`, { method: 'DELETE', headers: CSRF_HEADERS, credentials: 'same-origin' })
          .catch(() => {})
      }
      throw new UploadCanceled()
    }
    throw e
  } finally {
    p.signal?.removeEventListener('abort', onOuterAbort)
  }
}
