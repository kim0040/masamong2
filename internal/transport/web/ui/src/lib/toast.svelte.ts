// Toasts: polite status messages. Errors and toasts with an action stay until dismissed.
export type Toast = { id: number; kind: 'ok' | 'error' | 'info' | 'warn'; title: string; body?: string; action?: { label: string; run: () => void }; sticky: boolean; inDialog: boolean }

export const toasts = $state<Toast[]>([])
// The open modal dialogs, the top one last. The rest of the page is inert behind a modal dialog: a failure or warning
// raised while one is open is shown inside it, or it could be neither heard by a screen reader nor closed.
export const openDialogs = $state<string[]>([])
let seq = 0

/** Whether a toast belongs in the open dialog instead of the page's stack. One raised in a dialog that has closed
 * since goes back to the page. */
export const inDialog = (t: Toast) => t.inDialog && openDialogs.length > 0 && (t.kind === 'error' || t.kind === 'warn')

export function dialogOpened(id: string) {
  openDialogs.push(id)
  return () => {
    const i = openDialogs.indexOf(id)
    if (i >= 0) openDialogs.splice(i, 1)
  }
}

export function toast(kind: Toast['kind'], title: string, body?: string, action?: Toast['action']) {
  const id = ++seq
  const sticky = kind === 'error' || !!action
  toasts.push({ id, kind, title, body, action, sticky, inDialog: openDialogs.length > 0 })
  if (!sticky) setTimeout(() => dismiss(id), 4200)
  if (toasts.length > 5) toasts.splice(0, toasts.length - 5)
  return id
}

export function dismiss(id: number) {
  const i = toasts.findIndex((t) => t.id === id)
  if (i >= 0) toasts.splice(i, 1)
}
