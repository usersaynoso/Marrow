import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'

import { App } from './App'
import './index.css'
import { ApiError } from './lib/api'
import { ThemeProvider } from './lib/theme'
import { Toaster } from './ui/toast'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 10_000,
      refetchOnWindowFocus: false,
      retry: (count, err) => !(err instanceof ApiError && err.status < 500) && count < 2,
    },
  },
})

// A page left open while Marrow was updated asks for parts of the old version,
// which are gone. Loading it afresh gets the new one. Once a minute at most, so
// that a part which is really missing cannot reload the page for ever.
window.addEventListener('vite:preloadError', (e) => {
  try {
    if (Date.now() - Number(sessionStorage.getItem('marrow.reloaded') ?? 0) < 60_000) return
    sessionStorage.setItem('marrow.reloaded', String(Date.now()))
  } catch {
    return // Storage is unavailable, so there would be no telling the second time from the first.
  }
  e.preventDefault()
  location.reload()
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <ThemeProvider>
        <BrowserRouter>
          <div className="backdrop" aria-hidden />
          <App />
          <Toaster />
        </BrowserRouter>
      </ThemeProvider>
    </QueryClientProvider>
  </StrictMode>,
)
