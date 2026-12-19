import { useState } from 'react'
import type { ApiNode } from '../api/types'
import { hasThumb, icon, thumbUrl } from '../lib'

export function Thumb({ node, big }: { node: ApiNode; big?: boolean }) {
  const [failed, setFailed] = useState(false)
  if (node.kind === 'file' && hasThumb(node) && !failed)
    return (
      <img src={thumbUrl(node.id)} loading="lazy" alt="" onError={() => setFailed(true)}
        className="size-full rounded-lg bg-slate-100 object-cover" />
    )
  return <span className={big ? 'text-5xl' : 'text-2xl'}>{icon(node)}</span>
}
