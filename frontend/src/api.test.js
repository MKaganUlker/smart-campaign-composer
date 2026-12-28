import { test, expect, vi, afterEach } from 'vitest'
import { api, streamGenerate } from './api.js'

afterEach(() => vi.unstubAllGlobals())

// A Response whose body yields the given chunks, then ends (or fails).
function sse(chunks, failAtEnd = false) {
  const enc = new TextEncoder()
  const body = new ReadableStream({
    start(c) {
      for (const ch of chunks) c.enqueue(enc.encode(ch))
      failAtEnd ? c.error(new TypeError('network error')) : c.close()
    },
  })
  return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

test('a stream that ends without "done" is an error, not a finished text', async () => {
  vi.stubGlobal('fetch', async () => sse(['event: delta\ndata: {"text":"{\\"sms\\":\\"Fır"}\n\n']))
  const events = []
  await expect(streamGenerate(1, (e) => events.push(e))).rejects.toThrow(/yarıda kesildi/)
  expect(events).toEqual(['delta'])
})

test('a dropped connection while streaming gives a Turkish error', async () => {
  vi.stubGlobal('fetch', async () => sse(['event: delta\ndata: {"text":"x"}\n\n'], true))
  await expect(streamGenerate(1, () => {})).rejects.toThrow(/yarıda kesildi/)
})

test('a stream with "done" resolves', async () => {
  vi.stubGlobal('fetch', async () => sse(['event: delta\ndata: {"text":"x"}\n\n', 'event: done\ndata: {"content":{}}\n\n']))
  const events = []
  await streamGenerate(1, (e) => events.push(e))
  expect(events).toEqual(['delta', 'done'])
})

test('network failures are reported in Turkish', async () => {
  vi.stubGlobal('fetch', async () => { throw new TypeError('Failed to fetch') })
  await expect(api.listCampaigns()).rejects.toThrow(/Sunucuya ulaşılamadı/)
  await expect(streamGenerate(1, () => {})).rejects.toThrow(/Sunucuya ulaşılamadı/)
})
