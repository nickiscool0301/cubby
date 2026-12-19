import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from './client'
import type { ApiNode, Me, NodeDetail, OnConflict } from './types'

export const useMe = () =>
  useQuery({ queryKey: ['me'], queryFn: () => api<Me>('/api/me'), staleTime: 60_000 })

export const useNode = (id: string | null | undefined) =>
  useQuery({
    queryKey: ['node', id],
    queryFn: () => api<NodeDetail>(`/api/nodes/${id}`),
    enabled: !!id,
  })

export const useChildren = (id: string | null | undefined) =>
  useQuery({
    queryKey: ['children', id],
    queryFn: async () => (await api<{ items: ApiNode[] }>(`/api/nodes/${id}/children`)).items,
    enabled: !!id,
  })

export const fetchSummary = (id: string) => api<{ items: number; bytes: number }>(`/api/nodes/${id}/summary`)

export const useSummary = (id: string | null | undefined) =>
  useQuery({
    queryKey: ['summary', id],
    queryFn: () => fetchSummary(id!),
    enabled: !!id,
    gcTime: 0,
  })

function useInvalidating<V, R>(fn: (v: V) => Promise<R>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSuccess: () => {
      void qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'me' })
    },
  })
}

export const useCreateFolder = () =>
  useInvalidating((v: { parent_id: string; name: string; on_conflict?: OnConflict }) =>
    api<ApiNode>('/api/folders', { method: 'POST', body: { on_conflict: 'fail', ...v } }),
  )

export const usePatchNode = () =>
  useInvalidating((v: { id: string; name?: string; parent_id?: string; on_conflict?: OnConflict }) => {
    const { id, ...body } = v
    return api<ApiNode>(`/api/nodes/${id}`, { method: 'PATCH', body: { on_conflict: 'fail', ...body } })
  })

export const useDeleteNode = () =>
  useInvalidating((id: string) => api<void>(`/api/nodes/${id}`, { method: 'DELETE' }))

export const login = (username: string, password: string) =>
  api('/api/auth/login', { method: 'POST', body: { username, password } })
export const logout = () => api<void>('/api/auth/logout', { method: 'POST' })
