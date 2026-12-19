import { useState } from 'react'
import { formatSize } from '../lib'
import { uploads, useUploads } from '../upload/manager'
import { btnPlain, btnPrimary, Dialog } from './Dialog'

export function UploadPanel() {
  const { items, conflict } = useUploads()
  const [open, setOpen] = useState(true)
  const [all, setAll] = useState(false)
  if (!items.length && !conflict) return null

  const total = items.reduce((s, i) => s + i.file.size, 0)
  const loaded = items.reduce((s, i) => s + (i.status === 'done' ? i.file.size : i.loaded), 0)
  const active = items.some((i) => i.status === 'queued' || i.status === 'uploading')
  const pct = total ? Math.round((loaded / total) * 100) : 100

  return (
    <>
      {items.length > 0 && (
        <div className="fixed inset-x-0 bottom-0 z-40 mx-auto max-w-xl rounded-t-2xl border border-slate-200 bg-white shadow-2xl pb-[env(safe-area-inset-bottom)]">
          <div className="flex min-h-12 items-center gap-3 px-4">
            <button className="flex-1 py-2 text-left font-medium" onClick={() => setOpen(!open)}>
              {active ? `Uploading ${pct}%` : 'Uploads finished'} · {items.length} file{items.length > 1 ? 's' : ''}
            </button>
            {!active && (
              <button className="min-h-11 px-2 text-blue-600" onClick={() => uploads.clearFinished()}>
                Clear
              </button>
            )}
          </div>
          <div className="mx-4 mb-2 h-1.5 overflow-hidden rounded bg-slate-200">
            <div className="h-full bg-blue-600 transition-all" style={{ width: `${pct}%` }} />
          </div>
          {open && (
            <ul className="max-h-[40dvh] overflow-auto px-4 pb-2">
              {items.map((i) => (
                <li key={i.id} className="py-2 text-sm">
                  <div className="flex items-center gap-2">
                    <span className="min-w-0 flex-1 truncate">{i.file.name}</span>
                    <span className="shrink-0 text-xs text-slate-500">
                      {i.status === 'uploading' || i.status === 'queued'
                        ? `${formatSize(i.loaded)} / ${formatSize(i.file.size)}`
                        : i.status === 'done' ? 'Done' : i.status === 'canceled' ? 'Canceled' : 'Failed'}
                    </span>
                    {(i.status === 'uploading' || i.status === 'queued') && (
                      <button aria-label="Cancel upload" className="min-h-11 min-w-11 text-lg" onClick={() => uploads.cancel(i.id)}>
                        ✕
                      </button>
                    )}
                    {(i.status === 'error' || i.status === 'canceled') && (
                      <button className="min-h-11 px-2 text-blue-600" onClick={() => uploads.retry(i.id)}>
                        Retry
                      </button>
                    )}
                  </div>
                  {i.status === 'uploading' && (
                    <div className="h-1 overflow-hidden rounded bg-slate-200">
                      <div className="h-full bg-blue-500" style={{ width: `${(i.loaded / (i.file.size || 1)) * 100}%` }} />
                    </div>
                  )}
                  {i.error && <p className="text-xs text-red-600">{i.error}</p>}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
      {conflict && (
        <Dialog title={`"${conflict.name}" already exists`}>
          <p className="mb-3 text-sm text-slate-600">What should happen to the new file?</p>
          <label className="mb-4 flex min-h-11 items-center gap-2">
            <input type="checkbox" className="size-5" checked={all} onChange={(e) => setAll(e.target.checked)} />
            Apply to all
          </label>
          <div className="flex flex-col gap-2">
            <button className={btnPrimary} onClick={() => conflict.resolve('replace', all)}>Replace</button>
            <button className={btnPlain} onClick={() => conflict.resolve('keep_both', all)}>Keep both</button>
            <button className={btnPlain} onClick={() => conflict.resolve('cancel', all)}>Cancel</button>
          </div>
        </Dialog>
      )}
    </>
  )
}
