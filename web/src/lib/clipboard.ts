// Copying text. The browser's clipboard API only exists on https and on localhost, and most
// home servers are reached over plain http, so there the old way is used: select the text in
// a field off screen and ask the browser to copy it.

function copyByHand(text: string): boolean {
  const field = document.createElement('textarea')
  field.value = text
  field.setAttribute('readonly', '')
  field.style.cssText = 'position:fixed;top:0;left:0;opacity:0;pointer-events:none'
  // Inside an open dialog, so a focus trap does not take the selection away.
  const home = document.querySelector<HTMLElement>('[role="dialog"][aria-modal="true"]') ?? document.body
  const before = document.activeElement instanceof HTMLElement ? document.activeElement : null
  home.appendChild(field)
  field.select()
  field.setSelectionRange(0, text.length)
  let done = false
  try {
    done = document.execCommand('copy')
  } catch {
    done = false
  }
  field.remove()
  before?.focus()
  return done
}

/** Copies text to the clipboard; false when the browser would not. Call it from a click. */
export async function copyText(text: string): Promise<boolean> {
  if (window.isSecureContext && navigator.clipboard) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Refused (no permission, or the page is not in front): try the old way.
    }
  }
  return copyByHand(text)
}
