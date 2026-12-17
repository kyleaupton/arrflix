import { onTestFinished } from 'vitest'

/** Stands in for the browser's cache storage, which jsdom doesn't have. */
export function fakeCaches() {
  const stores = new Map<string, Map<string, Response>>()
  const open = async (name: string) => {
    const store = stores.get(name) ?? new Map<string, Response>()
    stores.set(name, store)
    return {
      put: async (key: string, response: Response) => void store.set(key, response),
      match: async (key: string) => store.get(key)?.clone(),
      delete: async (key: string) => store.delete(key),
    }
  }
  Object.defineProperty(globalThis, 'caches', { value: { open }, configurable: true })
  onTestFinished(() => void Reflect.deleteProperty(globalThis, 'caches'))
}
