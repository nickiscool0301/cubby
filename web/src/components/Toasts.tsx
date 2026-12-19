import { dismissToast, useToasts } from '../lib'

export function Toasts() {
  const toasts = useToasts()
  return (
    <div className="pointer-events-none fixed inset-x-0 top-0 z-[60] flex flex-col items-center gap-2 p-3 pt-[calc(0.75rem+env(safe-area-inset-top))]">
      {toasts.map((t) => (
        <button
          key={t.id}
          onClick={() => dismissToast(t.id)}
          className="pointer-events-auto max-w-md rounded-xl bg-slate-900 px-4 py-3 text-left text-sm text-white shadow-lg"
        >
          {t.text}
        </button>
      ))}
    </div>
  )
}
