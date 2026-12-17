import { beforeEach, expect, test, vi } from 'vitest'
import { fakeCaches } from '@/test/caches'
import { openApp } from './openApp'
import { OPENED, takeOpened } from './openedNotification'

function appWindow(state: { focused?: boolean; visibilityState?: string } = {}) {
  return {
    focused: false,
    visibilityState: 'hidden',
    focus: vi.fn(async () => {}),
    postMessage: vi.fn(),
    ...state,
  }
}

function appWindows(...open: ReturnType<typeof appWindow>[]) {
  return { matchAll: async () => open, openWindow: vi.fn(async () => null) }
}

beforeEach(() => fakeCaches())

test('with the app closed, a tapped notification opens it and leaves the page to go to', async () => {
  const windows = appWindows()
  await openApp(windows, '/requests?tab=queue')

  expect(windows.openWindow).toHaveBeenCalledWith('/requests?tab=queue')
  expect(await takeOpened()).toBe('/requests?tab=queue')
  expect(await takeOpened()).toBeUndefined()
})

test('with the app open, the window in use is told to go to the page', async () => {
  const background = appWindow()
  const visible = appWindow({ visibilityState: 'visible' })
  const windows = appWindows(background, visible)
  await openApp(windows, '/series/1399')

  expect(await takeOpened()).toBe('/series/1399')
  expect(visible.postMessage).toHaveBeenCalledWith(OPENED)
  expect(visible.focus).toHaveBeenCalled()
  expect(background.focus).not.toHaveBeenCalled()
  expect(windows.openWindow).not.toHaveBeenCalled()
})

test('a page never picked up does not redirect a later visit', async () => {
  await openApp(appWindows(), '/series/1399')
  vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 5 * 60_000)
  expect(await takeOpened()).toBeUndefined()
  vi.restoreAllMocks()
})
