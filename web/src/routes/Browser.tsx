import { useRef, useState, type DragEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useQueryClient } from '@tanstack/react-query'
import { logout, useChildren, useCreateFolder, useMe, useNode, usePatchNode } from '../api/hooks'
import type { ApiNode } from '../api/types'
import { ActionSheet, DeleteDialog, MoveDialog, NameDialog, type NodeAction } from '../components/Dialogs'
import { Thumb } from '../components/Thumb'
import { formatDate, formatSize } from '../lib'
import { uploads } from '../upload/manager'

type Modal = { kind: 'menu' | NodeAction; node: ApiNode } | { kind: 'newFolder' } | null

export default function Browser() {
  const { id } = useParams()
  const nav = useNavigate()
  const qc = useQueryClient()
  const me = useMe()
  const detail = useNode(id)
  const children = useChildren(id)
  const createFolder = useCreateFolder()
  const patch = usePatchNode()
  const [modal, setModal] = useState<Modal>(null)
  const [grid, setGrid] = useState(() => localStorage.getItem('cubby.view') === 'grid')
  const [dragging, setDragging] = useState(false)
  const fileInput = useRef<HTMLInputElement>(null)

  const close = () => setModal(null)
  const toggleView = () => {
    localStorage.setItem('cubby.view', grid ? 'list' : 'grid')
    setGrid(!grid)
  }
  const addFiles = (files: FileList | File[] | null) => {
    if (id && files && files.length) uploads.add(Array.from(files), id)
  }
  const onDrop = (e: DragEvent) => {
    e.preventDefault()
    setDragging(false)
    addFiles(e.dataTransfer.files)
  }
  const doLogout = async () => {
    await logout().catch(() => {})
    qc.clear()
    nav('/login', { replace: true })
  }

  const here = detail.data?.node
  const items = children.data ?? []
  const open = (n: ApiNode) => nav(n.kind === 'folder' ? `/f/${n.id}` : `/v/${n.id}`)

  return (
    <div
      className="mx-auto flex min-h-full max-w-3xl flex-col pb-40"
      onDragOver={(e) => { e.preventDefault(); setDragging(true) }}
      onDragLeave={(e) => e.currentTarget === e.target && setDragging(false)}
      onDrop={onDrop}
    >
      <header className="sticky top-0 z-10 border-b border-slate-200 bg-white/95 px-3 pb-2 pt-[calc(0.5rem+env(safe-area-inset-top))] backdrop-blur">
        <div className="flex items-center gap-2">
          <div className="flex flex-1 gap-1 overflow-x-auto">
            {me.data?.spaces.map((s) => (
              <Link key={s.id} to={`/f/${s.root_id}`}
                className={`flex min-h-11 items-center whitespace-nowrap rounded-full px-4 text-sm font-medium ${here?.space_id === s.id ? 'bg-blue-600 text-white' : 'bg-slate-100'}`}>
                {s.kind === 'shared' ? 'Shared' : 'My files'}
              </Link>
            ))}
          </div>
          <button className="min-h-11 px-2 text-sm text-slate-500" onClick={doLogout}>Sign out</button>
        </div>
        <nav aria-label="Breadcrumb" className="mt-1 flex flex-wrap items-center gap-x-1 text-sm">
          {detail.data?.path.map((p, i, a) => (
            <span key={p.id} className="flex items-center gap-1">
              {i === a.length - 1 ? (
                <span className="py-2 font-semibold">{i === 0 ? 'Home' : p.name}</span>
              ) : (
                <Link to={`/f/${p.id}`} className="py-2 text-blue-600">{i === 0 ? 'Home' : p.name}</Link>
              )}
              {i < a.length - 1 && <span className="text-slate-400">›</span>}
            </span>
          ))}
        </nav>
        <div className="mt-1 flex gap-2">
          <button className="min-h-11 flex-1 rounded-xl bg-blue-600 px-3 font-medium text-white active:opacity-70" onClick={() => fileInput.current?.click()}>
            ⬆︎ Upload
          </button>
          <button className="min-h-11 flex-1 rounded-xl bg-slate-100 px-3 font-medium active:opacity-70" onClick={() => setModal({ kind: 'newFolder' })}>
            ＋ Folder
          </button>
          <button aria-label="Toggle list/grid" className="min-h-11 min-w-11 rounded-xl bg-slate-100 active:opacity-70" onClick={toggleView}>
            {grid ? '☰' : '▦'}
          </button>
          <input ref={fileInput} type="file" multiple hidden onChange={(e) => { addFiles(e.target.files); e.target.value = '' }} />
        </div>
      </header>

      {dragging && (
        <div className="pointer-events-none fixed inset-3 z-30 flex items-center justify-center rounded-2xl border-4 border-dashed border-blue-500 bg-blue-50/80 text-xl font-semibold text-blue-700">
          Drop files to upload
        </div>
      )}

      <main className="flex-1 p-3">
        {detail.isError && <p className="p-4 text-slate-600">Folder not found. <Link className="text-blue-600" to="/">Go home</Link></p>}
        {children.isPending && !detail.isError && <p className="p-4 text-slate-500">Loading…</p>}
        {children.isSuccess && !items.length && <p className="p-8 text-center text-slate-500">This folder is empty.</p>}
        <ul className={grid ? 'grid grid-cols-3 gap-2 sm:grid-cols-4' : 'divide-y divide-slate-200 rounded-xl bg-white'}>
          {items.map((n) => (
            <li key={n.id} className={grid ? 'relative aspect-square overflow-hidden rounded-xl bg-white' : 'flex items-center'}>
              <button onClick={() => open(n)}
                className={grid ? 'flex size-full flex-col items-center justify-center p-1' : 'flex min-h-16 min-w-0 flex-1 items-center gap-3 px-3 py-2 text-left'}>
                <span className={grid ? 'flex min-h-0 w-full flex-1 items-center justify-center overflow-hidden' : 'flex size-12 shrink-0 items-center justify-center'}>
                  <Thumb node={n} big={grid} />
                </span>
                <span className={grid ? 'w-full truncate px-1 pr-9 text-center text-xs' : 'min-w-0 flex-1'}>
                  <span className={grid ? '' : 'block truncate font-medium'}>{n.name}</span>
                  {!grid && (
                    <span className="block text-xs text-slate-500">
                      {n.kind === 'file' ? `${formatSize(n.size)} · ` : ''}{formatDate(n.updated_at)}
                    </span>
                  )}
                </span>
              </button>
              <button aria-label={`Actions for ${n.name}`}
                className={`min-h-11 min-w-11 text-xl text-slate-500 ${grid ? 'absolute bottom-0 right-0' : ''}`}
                onClick={() => setModal({ kind: 'menu', node: n })}>
                ⋯
              </button>
            </li>
          ))}
        </ul>
      </main>

      {modal?.kind === 'menu' && (
        <ActionSheet node={modal.node} onClose={close} onAction={(a) => setModal({ kind: a, node: modal.node })} />
      )}
      {modal?.kind === 'newFolder' && id && (
        <NameDialog title="New folder" submitLabel="Create" busy={createFolder.isPending} onClose={close}
          onSubmit={(name) => createFolder.mutate({ parent_id: id, name }, { onSuccess: close })} />
      )}
      {modal?.kind === 'rename' && (
        <NameDialog title="Rename" initial={modal.node.name} submitLabel="Rename" busy={patch.isPending} onClose={close}
          onSubmit={(name) => patch.mutate({ id: modal.node.id, name }, { onSuccess: close })} />
      )}
      {modal?.kind === 'move' && <MoveDialog node={modal.node} onClose={close} />}
      {modal?.kind === 'delete' && <DeleteDialog node={modal.node} onClose={close} />}
    </div>
  )
}
