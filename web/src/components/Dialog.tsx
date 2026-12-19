import { useEffect, type ReactNode } from 'react'

export function Dialog({ title, onClose, children }: { title: string; onClose?: () => void; children: ReactNode }) {
  useEffect(() => {
    if (!onClose) return
    const h = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    window.addEventListener('keydown', h)
    return () => window.removeEventListener('keydown', h)
  }, [onClose])
  return (
    <div className="fixed inset-0 z-50 flex items-end justify-center bg-black/40 sm:items-center" onClick={onClose}>
      <div
        role="dialog"
        aria-modal="true"
        aria-label={title}
        onClick={(e) => e.stopPropagation()}
        className="max-h-[85dvh] w-full overflow-auto rounded-t-2xl bg-white p-4 pb-[calc(1rem+env(safe-area-inset-bottom))] shadow-xl sm:max-w-md sm:rounded-2xl"
      >
        <h2 className="mb-3 break-words text-lg font-semibold">{title}</h2>
        {children}
      </div>
    </div>
  )
}

export const btn = 'min-h-11 rounded-xl px-4 font-medium active:opacity-70 disabled:opacity-50'
export const btnPrimary = `${btn} bg-blue-600 text-white`
export const btnPlain = `${btn} bg-slate-100 text-slate-900`
export const btnDanger = `${btn} bg-red-600 text-white`
