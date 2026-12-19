import { describe, expect, it } from 'vitest'
import type { ApiNode } from '../api/types'
import { partCountFor, partRange, uploadFile, UploadCanceled, type UploadDeps } from './uploader'

const PART = 10
const node = (name: string): ApiNode => ({
  id: 'n1', space_id: 's', parent_id: 'p', kind: 'file', name, created_by: 'u', created_at: '', updated_at: '',
})
const j = (status: number, body?: unknown) =>
  new Response(body === undefined ? null : JSON.stringify(body), { status })

interface Fake {
  deps: UploadDeps
  puts: number[]
  calls: string[]
  inits: unknown[]
  maxInflight: () => number
  failures: Map<number, Response[]> // part -> queued failure responses
  existing: boolean
  received: number[]
  sleeps: number[]
}

function fake(): Fake {
  const f: Fake = {
    puts: [], calls: [], inits: [], failures: new Map(), existing: false, received: [], sleeps: [],
    maxInflight: () => max,
    deps: undefined as unknown as UploadDeps,
  }
  let inflight = 0
  let max = 0
  f.deps = {
    sha256Hex: async (b) => 'h' + b.size,
    sleep: async (ms) => { f.sleeps.push(ms) },
    fetch: async (input, init) => {
      const url = String(input)
      const method = init?.method ?? 'GET'
      f.calls.push(`${method} ${url}`)
      if (method !== 'GET') expect((init?.headers as Record<string, string>)['X-Cubby-CSRF']).toBe('1')
      if (url === '/api/uploads' && method === 'POST') {
        const body = JSON.parse(init!.body as string)
        f.inits.push(body)
        if (body.on_conflict === 'fail' && f.existing)
          return j(409, { code: 'name_conflict', message: 'exists', existing: node(body.name) })
        return j(201, { upload_id: 'u1', part_size: PART, part_count: partCountFor(body.size, PART) })
      }
      if (url === '/api/uploads/u1' && method === 'GET')
        return j(200, { upload_id: 'u1', status: 'open', part_size: PART, part_count: 5, received_parts: f.received })
      if (url === '/api/uploads/u1/complete') return j(200, node('x'))
      if (url === '/api/uploads/u1' && method === 'DELETE') return j(204)
      const m = url.match(/^\/api\/uploads\/u1\/parts\/(\d+)$/)
      if (m && method === 'PUT') {
        const n = Number(m[1])
        inflight++
        max = Math.max(max, inflight)
        await new Promise((r) => setTimeout(r, 5))
        inflight--
        f.puts.push(n)
        const fail = f.failures.get(n)?.shift()
        return fail ?? j(204)
      }
      return j(404, { code: 'not_found', message: 'nope' })
    },
  }
  return f
}

const file = (size: number, name = 'a.bin') => ({
  name, size, slice: (s: number, e: number) => new Blob([new Uint8Array(e - s)]),
})
const base = { parentId: 'p', resolveConflict: async () => 'cancel' as const, baseDelayMs: 100 }

describe('chunk math', () => {
  it('computes counts and ranges', () => {
    expect(partCountFor(25, 10)).toBe(3)
    expect(partCountFor(20, 10)).toBe(2)
    expect(partRange(25, 10, 0)).toEqual([0, 10])
    expect(partRange(25, 10, 2)).toEqual([20, 25])
  })
})

describe('uploadFile', () => {
  it('uploads all parts with a concurrency cap of 4 and reports progress', async () => {
    const f = fake()
    const progress: number[] = []
    await uploadFile(f.deps, { ...base, file: file(95), onProgress: (n) => progress.push(n) })
    expect([...f.puts].sort((a, b) => a - b)).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8, 9])
    expect(f.maxInflight()).toBe(4)
    expect(progress.at(-1)).toBe(95)
    expect(f.calls.at(-1)).toBe('POST /api/uploads/u1/complete')
  })

  it('retries a failing part with exponential backoff', async () => {
    const f = fake()
    f.failures.set(1, [j(503, { code: 'x', message: 'x' }), j(422, { code: 'checksum_mismatch', message: 'x' })])
    await uploadFile(f.deps, { ...base, file: file(30), concurrency: 1 })
    expect(f.puts.filter((n) => n === 1)).toHaveLength(3)
    expect(f.sleeps).toEqual([100, 200])
  })

  it('gives up after 3 retries', async () => {
    const f = fake()
    f.failures.set(0, Array.from({ length: 10 }, () => j(500, { code: 'x', message: 'boom' })))
    await expect(uploadFile(f.deps, { ...base, file: file(10) })).rejects.toMatchObject({ status: 500 })
    expect(f.puts.filter((n) => n === 0)).toHaveLength(4)
  })

  it('does not retry non-retryable errors', async () => {
    const f = fake()
    f.failures.set(0, [j(404, { code: 'not_found', message: 'x' })])
    await expect(uploadFile(f.deps, { ...base, file: file(10) })).rejects.toMatchObject({ status: 404 })
    expect(f.puts).toHaveLength(1)
  })

  it('resume skips received parts', async () => {
    const f = fake()
    f.received = [0, 1, 3]
    const progress: number[] = []
    await uploadFile(f.deps, { ...base, file: file(45), resumeUploadId: 'u1', onProgress: (n) => progress.push(n) })
    expect(f.calls).not.toContain('POST /api/uploads')
    expect([...f.puts].sort()).toEqual([2, 4])
    expect(progress[0]).toBe(30)
    expect(progress.at(-1)).toBe(45)
  })

  it('conflict: replace re-inits with the chosen policy', async () => {
    const f = fake()
    f.existing = true
    await uploadFile(f.deps, { ...base, file: file(10), resolveConflict: async () => 'replace' })
    expect(f.inits.map((i) => (i as { on_conflict: string }).on_conflict)).toEqual(['fail', 'replace'])
  })

  it('conflict: keep_both works and cancel aborts without uploading', async () => {
    const f = fake()
    f.existing = true
    await uploadFile(f.deps, { ...base, file: file(10), resolveConflict: async () => 'keep_both' })
    expect((f.inits[1] as { on_conflict: string }).on_conflict).toBe('keep_both')

    const g = fake()
    g.existing = true
    await expect(uploadFile(g.deps, { ...base, file: file(10) })).rejects.toBeInstanceOf(UploadCanceled)
    expect(g.puts).toHaveLength(0)
  })

  it('abort signal cancels and DELETEs the upload', async () => {
    const f = fake()
    const ctrl = new AbortController()
    const p = uploadFile(f.deps, { ...base, file: file(100), signal: ctrl.signal, onUploadId: () => ctrl.abort() })
    await expect(p).rejects.toBeInstanceOf(UploadCanceled)
    expect(f.calls).toContain('DELETE /api/uploads/u1')
  })
})
