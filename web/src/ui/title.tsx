import { useEffect } from 'react'

/** Names the browser tab: "The Matrix - Marrow". Goes back to plain "Marrow" when the page is left. */
export function PageTitle({ title }: { title: string }) {
  useEffect(() => {
    document.title = title ? `${title} - Marrow` : 'Marrow'
    return () => {
      document.title = 'Marrow'
    }
  }, [title])
  return null
}
