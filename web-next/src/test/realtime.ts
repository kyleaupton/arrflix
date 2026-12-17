import { onTestFinished } from 'vitest'
import { HttpResponse } from 'msw'
import { handleEventsStream } from '@/client/msw.gen'
import { connect, reset } from '@/realtime/connection'
import { server } from './server'

/**
 * Serves the event stream from MSW. Each connection the app opens is recorded
 * in `requests` and greeted with `ready`; `send` delivers one SSE frame on the newest one and `drop`
 * ends it, as a server restart does. The app's connection is torn down when the
 * test finishes.
 */
export function serveEventStream() {
  const encoder = new TextEncoder()
  const frame = (event: string, data: unknown, id?: string) =>
    encoder.encode(`${id ? `id: ${id}\n` : ''}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`)
  const requests: Request[] = []
  let controller: ReadableStreamDefaultController<Uint8Array> | undefined
  server.use(
    handleEventsStream(({ request }) => {
      requests.push(request)
      const body = new ReadableStream<Uint8Array>({
        start(c) {
          controller = c
          c.enqueue(frame('ready', { ok: true, sessionId: 'session-1' }))
        },
      })
      return new HttpResponse(body, { headers: { 'Content-Type': 'text/event-stream' } })
    }),
  )
  onTestFinished(() => reset())

  return {
    requests,
    send(event: string, data: unknown, id?: string) {
      controller?.enqueue(frame(event, data, id))
    },
    drop() {
      controller?.close()
    },
  }
}

/**
 * Opens the app's realtime connection against an MSW-served event stream and
 * returns the stream. The frames travel the same path a server's do: the SSE
 * reader parses them and the connection dispatches them to whatever bindings
 * are installed. Wait for `isConnected` before sending.
 */
export function openEventStream() {
  const stream = serveEventStream()
  connect()
  return stream
}
