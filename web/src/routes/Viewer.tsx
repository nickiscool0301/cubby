import { useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { notifyUnauthorized } from '../api/client'
import { useChildren, useNode } from '../api/hooks'
import type { ApiNode } from '../api/types'
import { btnPrimary } from '../components/Dialog'
import { DeleteDialog } from '../components/Dialogs'
import { highlight } from '../highlight'
import { contentUrl, fileKind, formatSize, LANGS } from '../lib'
import type { ThemedToken } from 'shiki/core'

const MAX_TEXT = 1024 * 1024

function TextView({ node }: { node: ApiNode }) {
  const [text, setText] = useState<string | null>(null)
  const [tokens, setTokens] = useState<ThemedToken[][] | null>(null)
  const [err, setErr] = useState('')
  const tooBig = (node.size ?? 0) > MAX_TEXT

  useEffect(() => {
    if (tooBig) return
    let live = true
    setText(null)
    setTokens(null)
    ;(async () => {
      const res = await fetch(contentUrl(node.id), { credentials: 'same-origin' })
      if (res.status === 401) return notifyUnauthorized()
      if (!res.ok) throw new Error(`Could not load file (${res.status})`)
      const t = await res.text()
      if (!live) return
      setText(t)
      const ext = node.name.split('.').pop()?.toLowerCase() ?? ''
      const tk = await highlight(t, LANGS[ext]).catch(() => null)
      if (live) setTokens(tk)
    })().catch((e: Error) => live && setErr(e.message))
    return () => { live = false }
  }, [node.id, node.name, tooBig])

  if (tooBig) return <Fallback node={node} note="Too large to preview (over 1 MB)." />
  if (err) return <p className="p-4 text-red-400">{err}</p>
  if (text === null) return <p className="p-4 text-slate-400">Loading…</p>
  return (
    <pre className="min-h-full overflow-auto bg-[#24292e] p-3 text-[13px] leading-5 text-slate-200">
      <code>
        {tokens
          ? tokens.map((line, i) => (
              <div key={i}>
                {line.map((t, j) => <span key={j} style={{ color: t.color }}>{t.content}</span>)}
                {line.length === 0 && '\n'}
              </div>
            ))
          : text}
      </code>
    </pre>
  )
}

function Fallback({ node, note }: { node: ApiNode; note?: string }) {
  return (
    <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center text-white">
      <div className="text-6xl">📦</div>
      <p className="break-all">{node.name}</p>
      <p className="text-sm text-slate-300">{note ?? 'No preview available.'} {formatSize(node.size)}</p>
      <a className={btnPrimary + ' inline-flex items-center'} href={contentUrl(node.id, true)}>Download</a>
    </div>
  )
}

export default function Viewer() {
  const { id } = useParams()
  const nav = useNavigate()
  const detail = useNode(id)
  const node = detail.data?.node
  const siblings = useChildren(node?.parent_id)
  const [del, setDel] = useState(false)
  const touchX = useRef<number | null>(null)

  const files = (siblings.data ?? []).filter((n) => n.kind === 'file')
  const idx = files.findIndex((n) => n.id === id)
  const prev = idx > 0 ? files[idx - 1] : undefined
  const next = idx >= 0 && idx < files.length - 1 ? files[idx + 1] : undefined
  const back = node?.parent_id ? `/f/${node.parent_id}` : '/'
  const go = (n?: ApiNode) => n && nav(`/v/${n.id}`, { replace: true })

  useEffect(() => {
    const h = (e: KeyboardEvent) => {
      if (del) return
      if (e.key === 'ArrowLeft') go(prev)
      else if (e.key === 'ArrowRight') go(next)
      else if (e.key === 'Escape') nav(back)
    }
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  })

  const kind = node ? fileKind(node) : 'other'
  const bar = 'flex min-h-11 min-w-11 items-center justify-center rounded-lg px-2 text-white active:bg-white/20 disabled:opacity-30'

  return (
    <div className="fixed inset-0 flex flex-col bg-black text-white">
      <header className="flex items-center gap-1 bg-black/80 px-2 pb-1 pt-[calc(0.25rem+env(safe-area-inset-top))]">
        <Link to={back} className={bar} aria-label="Back to folder">‹ Back</Link>
        <h1 className="min-w-0 flex-1 truncate text-center text-sm">{node?.name ?? ''}</h1>
        <button className={bar} disabled={!prev} onClick={() => go(prev)} aria-label="Previous file">←</button>
        <button className={bar} disabled={!next} onClick={() => go(next)} aria-label="Next file">→</button>
        {node && <a className={bar} href={contentUrl(node.id, true)} aria-label="Download">⬇︎</a>}
        {node && <button className={bar} onClick={() => setDel(true)} aria-label="Delete">🗑</button>}
      </header>
      <div
        className="min-h-0 flex-1 overflow-auto"
        onTouchStart={(e) => { touchX.current = e.touches[0].clientX }}
        onTouchEnd={(e) => {
          if (touchX.current === null || kind === 'text') return
          const dx = e.changedTouches[0].clientX - touchX.current
          touchX.current = null
          if (dx > 70) go(prev)
          else if (dx < -70) go(next)
        }}
      >
        {detail.isError && <p className="p-6">File not found.</p>}
        {node && kind === 'image' && <img key={node.id} src={contentUrl(node.id)} alt={node.name} className="mx-auto h-full w-full object-contain" />}
        {node && kind === 'video' && <video key={node.id} src={contentUrl(node.id)} controls playsInline className="mx-auto h-full w-full" />}
        {node && kind === 'pdf' && (
          <div className="flex h-full flex-col">
            <iframe key={node.id} src={contentUrl(node.id)} title={node.name} className="min-h-0 flex-1 bg-white" />
            <a className="p-3 text-center text-blue-300 underline" href={contentUrl(node.id)} target="_blank" rel="noreferrer">Open PDF in new tab</a>
          </div>
        )}
        {node && kind === 'text' && <TextView node={node} />}
        {node && kind === 'other' && <Fallback node={node} />}
      </div>
      {del && node && <DeleteDialog node={node} onClose={() => setDel(false)} onDeleted={() => nav(back, { replace: true })} />}
    </div>
  )
}
