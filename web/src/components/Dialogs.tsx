import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { useChildren, useDeleteNode, useMe, useNode, usePatchNode, useSummary } from '../api/hooks'
import type { ApiNode } from '../api/types'
import { contentUrl, formatSize, icon } from '../lib'
import { btnDanger, btnPlain, btnPrimary, Dialog } from './Dialog'

export function NameDialog(props: {
  title: string; initial?: string; submitLabel: string; busy?: boolean
  onSubmit: (name: string) => void; onClose: () => void
}) {
  const [name, setName] = useState(props.initial ?? '')
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (name.trim()) props.onSubmit(name.trim())
  }
  return (
    <Dialog title={props.title} onClose={props.onClose}>
      <form onSubmit={submit} className="space-y-3">
        <input autoFocus className="min-h-12 w-full rounded-xl border border-slate-300 px-4" value={name}
          autoCapitalize="none" autoCorrect="off" onChange={(e) => setName(e.target.value)} />
        <div className="flex gap-2">
          <button type="button" className={`${btnPlain} flex-1`} onClick={props.onClose}>Cancel</button>
          <button className={`${btnPrimary} flex-1`} disabled={props.busy || !name.trim()}>{props.submitLabel}</button>
        </div>
      </form>
    </Dialog>
  )
}

export function DeleteDialog({ node, onClose, onDeleted }: { node: ApiNode; onClose: () => void; onDeleted?: () => void }) {
  const isFolder = node.kind === 'folder'
  const summary = useSummary(isFolder ? node.id : null)
  const del = useDeleteNode()
  const text = isFolder
    ? summary.data
      ? `Delete ${node.name} and its ${summary.data.items} item${summary.data.items === 1 ? '' : 's'}? This can't be undone.`
      : summary.isError ? `Delete ${node.name} and everything in it? This can't be undone.` : 'Counting items…'
    : `Delete ${node.name}? This can't be undone.`
  return (
    <Dialog title="Delete" onClose={onClose}>
      <p className="mb-4 break-words">{text}</p>
      <div className="flex gap-2">
        <button className={`${btnPlain} flex-1`} onClick={onClose}>Cancel</button>
        <button className={`${btnDanger} flex-1`} disabled={del.isPending || (isFolder && summary.isPending)}
          onClick={() => del.mutate(node.id, { onSuccess: () => { onClose(); onDeleted?.() } })}>
          Delete
        </button>
      </div>
    </Dialog>
  )
}

export function MoveDialog({ node, onClose }: { node: ApiNode; onClose: () => void }) {
  const me = useMe()
  const [dir, setDir] = useState(node.parent_id ?? me.data?.spaces[0]?.root_id ?? '')
  const detail = useNode(dir)
  const children = useChildren(dir)
  const patch = usePatchNode()
  const folders = (children.data ?? []).filter((c) => c.kind === 'folder' && c.id !== node.id)
  const here = detail.data?.node
  return (
    <Dialog title={`Move ${node.name}`} onClose={onClose}>
      <div className="mb-2 flex gap-2">
        {me.data?.spaces.map((s) => (
          <button key={s.id} onClick={() => setDir(s.root_id)}
            className={`min-h-11 rounded-full px-4 text-sm ${here?.space_id === s.id ? 'bg-blue-600 text-white' : 'bg-slate-100'}`}>
            {s.kind === 'shared' ? 'Shared' : 'My files'}
          </button>
        ))}
      </div>
      <div className="mb-2 flex flex-wrap items-center gap-1 text-sm text-slate-600">
        {detail.data?.path.map((p, i) => (
          <button key={p.id} className="min-h-9 underline" onClick={() => setDir(p.id)}>
            {i === 0 ? 'Root' : p.name}{' ›'}
          </button>
        ))}
      </div>
      <ul className="mb-3 max-h-[40dvh] divide-y overflow-auto rounded-xl border border-slate-200">
        {folders.map((f) => (
          <li key={f.id}>
            <button className="flex min-h-12 w-full items-center gap-2 px-3 text-left" onClick={() => setDir(f.id)}>
              <span>📁</span><span className="truncate">{f.name}</span>
            </button>
          </li>
        ))}
        {!folders.length && <li className="p-3 text-sm text-slate-500">{children.isPending ? 'Loading…' : 'No subfolders'}</li>}
      </ul>
      <div className="flex gap-2">
        <button className={`${btnPlain} flex-1`} onClick={onClose}>Cancel</button>
        <button className={`${btnPrimary} flex-1`} disabled={patch.isPending || !here || here.id === node.parent_id}
          onClick={() => patch.mutate({ id: node.id, parent_id: dir }, { onSuccess: onClose })}>
          Move here
        </button>
      </div>
    </Dialog>
  )
}

export type NodeAction = 'rename' | 'move' | 'delete'

export function ActionSheet({ node, onClose, onAction }: { node: ApiNode; onClose: () => void; onAction: (a: NodeAction) => void }) {
  const nav = useNavigate()
  const row = 'flex min-h-12 w-full items-center rounded-xl px-3 text-left active:bg-slate-100'
  return (
    <Dialog title={`${icon(node)} ${node.name}`} onClose={onClose}>
      {node.kind === 'file' && (
        <>
          <button className={row} onClick={() => { onClose(); nav(`/v/${node.id}`) }}>Open</button>
          <a className={row} href={contentUrl(node.id, true)} onClick={onClose}>Download</a>
        </>
      )}
      <button className={row} onClick={() => onAction('rename')}>Rename</button>
      <button className={row} onClick={() => onAction('move')}>Move…</button>
      <button className={`${row} text-red-600`} onClick={() => onAction('delete')}>Delete</button>
      {node.size !== undefined && <p className="mt-2 px-3 text-xs text-slate-500">{formatSize(node.size)}</p>}
    </Dialog>
  )
}
