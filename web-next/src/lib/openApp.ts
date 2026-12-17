import { leaveOpened, OPENED } from './openedNotification'

// The parts used of the worker's own types, which clash with the DOM's.
interface AppWindow {
  focused: boolean
  visibilityState: string
  focus(): Promise<unknown>
  postMessage(message: string): void
}
interface AppWindows {
  matchAll(options: { type: 'window'; includeUncontrolled: boolean }): Promise<readonly AppWindow[]>
  openWindow(path: string): Promise<{ postMessage(message: string): void } | null>
}

/**
 * Brings the app to the front at a page. A window that is already open navigates
 * itself, so nothing reloads.
 */
export async function openApp(windows: AppWindows, path: string): Promise<void> {
  // First, and whatever happens next: iOS can open the app at its home page even
  // when told to open this one.
  await leaveOpened(path)
  const open = await windows.matchAll({ type: 'window', includeUncontrolled: true })
  const target =
    open.find((w) => w.focused) ?? open.find((w) => w.visibilityState === 'visible') ?? open[0]
  if (!target) {
    const opened = await windows.openWindow(path)
    opened?.postMessage(OPENED)
    return
  }
  target.postMessage(OPENED)
  await target.focus()
}
