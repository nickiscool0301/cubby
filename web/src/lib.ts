import { useSyncExternalStore } from 'react'
import type { ApiNode } from './api/types'

export function formatSize(n?: number): string {
  if (n === undefined) return ''
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = n
  while (v >= 1024 && i < u.length - 1) {
    v /= 1024
    i++
  }
  return `${i === 0 ? v : v.toFixed(v < 10 ? 1 : 0)} ${u[i]}`
}

export function formatDate(s: string): string {
  return new Date(s).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
}

export const contentUrl = (id: string, download = false) =>
  `/api/files/${id}/content${download ? '?download=1' : ''}`
export const thumbUrl = (id: string) => `/api/files/${id}/thumbnail`

const ext = (name: string) => name.split('.').pop()?.toLowerCase() ?? ''

export type FileKind = 'image' | 'video' | 'pdf' | 'text' | 'other'
const THUMB_MIMES = ['image/jpeg', 'image/png', 'image/gif', 'image/webp']
export const hasThumb = (n: ApiNode) => THUMB_MIMES.includes(n.mime_type ?? '')

export const LANGS: Record<string, string> = {
  js: 'javascript', mjs: 'javascript', cjs: 'javascript', jsx: 'jsx', ts: 'typescript', tsx: 'tsx',
  json: 'json', py: 'python', go: 'go', rs: 'rust', sh: 'bash', bash: 'bash', zsh: 'bash',
  yml: 'yaml', yaml: 'yaml', html: 'html', css: 'css', md: 'markdown', sql: 'sql', c: 'c', h: 'c',
  cpp: 'cpp', java: 'java', swift: 'swift', toml: 'toml',
}

export function fileKind(n: ApiNode): FileKind {
  const m = n.mime_type ?? ''
  const e = ext(n.name)
  if (m.startsWith('image/') && m !== 'image/svg+xml') return 'image'
  if (m.startsWith('video/')) return 'video'
  if (m === 'application/pdf' || e === 'pdf') return 'pdf'
  if (m.startsWith('text/') || m === 'application/json' || e in LANGS || ['txt', 'log', 'csv', 'ini', 'env', 'xml'].includes(e))
    return 'text'
  return 'other'
}

export function icon(n: ApiNode): string {
  if (n.kind === 'folder') return '📁'
  switch (fileKind(n)) {
    case 'image': return '🖼️'
    case 'video': return '🎞️'
    case 'pdf': return '📕'
    case 'text': return '📄'
    default: return '📦'
  }
}

// --- tiny toast store ---
export interface Toast { id: number; text: string }
let toasts: Toast[] = []
let nextId = 1
const subs = new Set<() => void>()
const emit = () => subs.forEach((f) => f())

export function toast(text: string) {
  const t = { id: nextId++, text }
  toasts = [...toasts, t]
  emit()
  setTimeout(() => {
    toasts = toasts.filter((x) => x !== t)
    emit()
  }, 6000)
}
export function dismissToast(id: number) {
  toasts = toasts.filter((x) => x.id !== id)
  emit()
}
export const useToasts = () =>
  useSyncExternalStore(
    (f) => (subs.add(f), () => subs.delete(f)),
    () => toasts,
  )
