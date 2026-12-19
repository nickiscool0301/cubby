import { useSyncExternalStore } from 'react'
import { notifyUnauthorized } from '../api/client'
import { ApiError, friendlyMessage } from '../api/errors'
import type { ApiNode } from '../api/types'
import { toast } from '../lib'
import { realDeps, uploadFile, UploadCanceled, type ConflictChoice } from './uploader'

export type ItemStatus = 'queued' | 'uploading' | 'done' | 'error' | 'canceled'

export interface UploadItem {
  id: number
  file: File
  parentId: string
  status: ItemStatus
  loaded: number
  error?: string
  uploadId?: string
}

export interface PendingConflict {
  name: string
  existing: ApiNode
  resolve: (choice: ConflictChoice, applyToAll: boolean) => void
}

export interface Snapshot {
  items: UploadItem[]
  conflict: PendingConflict | null
}

class UploadManager {
  private items: UploadItem[] = []
  private conflict: PendingConflict | null = null
  private remembered: ConflictChoice | null = null
  private ctrls = new Map<number, AbortController>()
  private subs = new Set<() => void>()
  private nextId = 1
  private running = false
  snapshot: Snapshot = { items: [], conflict: null }
  onFileDone: (parentId: string) => void = () => {}

  subscribe = (f: () => void) => {
    this.subs.add(f)
    return () => this.subs.delete(f)
  }
  getSnapshot = () => this.snapshot

  private emit() {
    this.snapshot = { items: this.items, conflict: this.conflict }
    this.subs.forEach((f) => f())
  }
  private update(id: number, patch: Partial<UploadItem>) {
    this.items = this.items.map((i) => (i.id === id ? { ...i, ...patch } : i))
    this.emit()
  }

  add(files: File[], parentId: string) {
    const added = files.map<UploadItem>((file) => ({
      id: this.nextId++, file, parentId, status: 'queued', loaded: 0,
    }))
    this.items = [...this.items, ...added]
    this.emit()
    void this.pump()
  }

  cancel(id: number) {
    const item = this.items.find((i) => i.id === id)
    if (!item) return
    if (item.status === 'uploading') this.ctrls.get(id)?.abort()
    else if (item.status === 'queued') this.update(id, { status: 'canceled' })
  }

  retry(id: number) {
    this.update(id, { status: 'queued', error: undefined })
    void this.pump()
  }

  clearFinished() {
    this.items = this.items.filter((i) => i.status === 'queued' || i.status === 'uploading')
    this.emit()
  }

  private resolveConflict = (name: string, existing: ApiNode): Promise<ConflictChoice> => {
    if (this.remembered) return Promise.resolve(this.remembered)
    return new Promise((resolve) => {
      this.conflict = {
        name,
        existing,
        resolve: (choice, all) => {
          if (all) this.remembered = choice
          this.conflict = null
          this.emit()
          resolve(choice)
        },
      }
      this.emit()
    })
  }

  private async pump() {
    if (this.running) return
    this.running = true
    try {
      for (;;) {
        const item = this.items.find((i) => i.status === 'queued')
        if (!item) break
        const ctrl = new AbortController()
        this.ctrls.set(item.id, ctrl)
        this.update(item.id, { status: 'uploading', loaded: 0 })
        try {
          await uploadFile(realDeps, {
            file: item.file,
            parentId: item.parentId,
            signal: ctrl.signal,
            resumeUploadId: item.uploadId,
            resolveConflict: (existing) => this.resolveConflict(item.file.name, existing),
            onProgress: (loaded) => this.update(item.id, { loaded }),
            onUploadId: (uploadId) => this.update(item.id, { uploadId }),
          })
          this.update(item.id, { status: 'done', loaded: item.file.size, uploadId: undefined })
          this.onFileDone(item.parentId)
        } catch (e) {
          if (e instanceof UploadCanceled) {
            this.update(item.id, { status: 'canceled', uploadId: undefined })
          } else {
            const msg = friendlyMessage(e)
            this.update(item.id, { status: 'error', error: msg })
            toast(`${item.file.name}: ${msg}`)
            if (e instanceof ApiError && e.status === 401) notifyUnauthorized()
          }
        } finally {
          this.ctrls.delete(item.id)
        }
      }
    } finally {
      this.running = false
      this.remembered = null
    }
  }
}

export const uploads = new UploadManager()
export const useUploads = () => useSyncExternalStore(uploads.subscribe, uploads.getSnapshot)
