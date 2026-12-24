import { useEffect, useRef } from 'react'

/** Put at the end of a long list that is drawn in steps: asks for the next step shortly before it scrolls into view. */
export function More({ shown, of, onMore }: { shown: number; of: number; onMore: () => void }) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!ref.current || shown >= of) return
    const near = new IntersectionObserver((seen) => seen.some((s) => s.isIntersecting) && onMore(), { root: document.getElementById('main'), rootMargin: '1500px 0px' })
    near.observe(ref.current)
    return () => near.disconnect()
  }, [shown, of, onMore])
  return shown < of ? <div ref={ref} aria-hidden className="h-px" /> : null
}
