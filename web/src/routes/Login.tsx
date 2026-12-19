import { useState, type FormEvent } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from 'react-router-dom'
import { login } from '../api/hooks'
import { friendlyMessage } from '../api/errors'
import { btnPrimary } from '../components/Dialog'

export default function Login() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const nav = useNavigate()
  const qc = useQueryClient()

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError('')
    try {
      await login(username, password)
      await qc.invalidateQueries({ queryKey: ['me'] })
      nav('/', { replace: true })
    } catch (err) {
      setError(friendlyMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const field = 'min-h-12 w-full rounded-xl border border-slate-300 bg-white px-4'
  return (
    <main className="flex min-h-full items-center justify-center p-6 pt-[env(safe-area-inset-top)]">
      <form onSubmit={submit} className="w-full max-w-sm space-y-4">
        <h1 className="text-center text-3xl font-bold">📁 Cubby</h1>
        <input className={field} placeholder="Username" autoCapitalize="none" autoCorrect="off" autoComplete="username"
          value={username} onChange={(e) => setUsername(e.target.value)} required />
        <input className={field} placeholder="Password" type="password" autoComplete="current-password"
          value={password} onChange={(e) => setPassword(e.target.value)} required />
        {error && <p role="alert" className="text-sm text-red-600">{error}</p>}
        <button className={`${btnPrimary} w-full`} disabled={busy}>{busy ? 'Signing in…' : 'Sign in'}</button>
      </form>
    </main>
  )
}
