import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { MutationCache, QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { BrowserRouter } from 'react-router-dom'
import { ApiError, friendlyMessage } from './api/errors'
import { toast } from './lib'
import App from './App'
import './index.css'

const report = (e: unknown) => {
  if (e instanceof ApiError && e.status === 401) return // handled by redirect
  toast(friendlyMessage(e))
}

const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError: (e, q) => q.state.data === undefined && q.queryKey[0] !== 'me' && report(e) }),
  mutationCache: new MutationCache({ onError: report }),
  defaultOptions: {
    queries: {
      retry: (n, e) => !(e instanceof ApiError && e.status >= 400 && e.status < 500) && n < 2,
      refetchOnWindowFocus: true,
    },
  },
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
)
