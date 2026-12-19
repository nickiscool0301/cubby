import { useEffect } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Navigate, Route, Routes, useNavigate } from 'react-router-dom'
import { setUnauthorizedHandler } from './api/client'
import { useMe } from './api/hooks'
import { Toasts } from './components/Toasts'
import { UploadPanel } from './components/UploadPanel'
import { uploads } from './upload/manager'
import Browser from './routes/Browser'
import Login from './routes/Login'
import Viewer from './routes/Viewer'

function Home() {
  const me = useMe()
  if (me.isPending) return <p className="p-6 text-slate-500">Loading…</p>
  const root = me.data?.spaces[0]?.root_id
  return root ? <Navigate to={`/f/${root}`} replace /> : <p className="p-6">No spaces available.</p>
}

export default function App() {
  const nav = useNavigate()
  const qc = useQueryClient()
  useEffect(() => {
    setUnauthorizedHandler(() => {
      qc.clear()
      nav('/login', { replace: true })
    })
    uploads.onFileDone = (parentId) => void qc.invalidateQueries({ queryKey: ['children', parentId] })
  }, [nav, qc])

  return (
    <>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="/" element={<Home />} />
        <Route path="/f/:id" element={<Browser />} />
        <Route path="/v/:id" element={<Viewer />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
      <UploadPanel />
      <Toasts />
    </>
  )
}
