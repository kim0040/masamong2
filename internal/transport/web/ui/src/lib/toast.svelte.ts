// Toasts: polite status messages. Errors and toasts with an action stay until dismissed.
export type Toast = { id: number; kind: 'ok' | 'error' | 'info' | 'warn'; title: string; body?: string; action?: { label: string; run: () => void }; sticky: boolean; dialog?: string }

export const toasts = $state<Toast[]>([])
// The open modal dialogs, the top one last. The rest of the page is inert behind a modal dialog: a failure or warning
// raised while one is open is shown inside it, or it could be neither heard by a screen reader nor closed.
export const openDialogs = $state<string[]>([])
let seq = 0

/** Whether a toast belongs in an open dialog instead of the page's stack. */
export const inDialog = (t: Toast) => !!t.dialog && openDialogs.includes(t.dialog) && (t.kind === 'error' || t.kind === 'warn')

export function dialogOpened(id: string) {
  openDialogs.push(id)
  return () => {
    const i = openDialogs.indexOf(id)
    if (i >= 0) openDialogs.splice(i, 1)
    // its messages move to the dialog below, or to the page: the same dialog opened again starts clean
    for (const t of toasts) if (t.dialog === id) t.dialog = openDialogs.at(-1)
  }
}

export function toast(kind: Toast['kind'], title: string, body?: string, action?: Toast['action']) {
  const id = ++seq
  const sticky = kind === 'error' || !!action
  toasts.push({ id, kind, title, body, action, sticky, dialog: openDialogs.at(-1) })
  if (!sticky) setTimeout(() => dismiss(id), 4200)
  if (toasts.length > 5) toasts.splice(0, toasts.length - 5)
  return id
}

export function dismiss(id: number) {
  const i = toasts.findIndex((t) => t.id === id)
  if (i >= 0) toasts.splice(i, 1)
}
