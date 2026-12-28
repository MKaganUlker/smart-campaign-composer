// Thin wrappers around the backend API.

const OFFLINE = 'Sunucuya ulaşılamadı. Bağlantınızı kontrol edip tekrar deneyin.'
const CUT = 'Metin üretimi yarıda kesildi. "Yeniden üret" ile tekrar deneyin.'

// fetch rejects with an English TypeError ("Failed to fetch") when the
// server cannot be reached; the UI shows a Turkish message instead.
async function send(path, options) {
  try {
    return await fetch(path, options)
  } catch {
    throw new Error(OFFLINE)
  }
}

async function request(method, path, body) {
  const res = await send(path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = new Error(data.error || `Sunucu hatası (HTTP ${res.status}).`)
    err.issues = data.issues || []
    throw err
  }
  return data
}

export const api = {
  info: () => request('GET', '/api/info'),
  listCampaigns: () => request('GET', '/api/campaigns'),
  getCampaign: (id) => request('GET', `/api/campaigns/${id}`),
  createCampaign: (brief) => request('POST', '/api/campaigns', { brief }),
  approve: (id, content) => request('POST', `/api/campaigns/${id}/approve`, content),
  retryFailed: (id) => request('POST', `/api/campaigns/${id}/retry-failed`),
}

// POST /generate answers with Server-Sent Events. EventSource only supports
// GET, so the stream is read with fetch and parsed here. The stream counts as
// finished only after a "done" or "error" event; if the connection ends
// earlier the text is incomplete and this rejects, so it cannot be approved.
export async function streamGenerate(id, onEvent) {
  const res = await send(`/api/campaigns/${id}/generate`, { method: 'POST' })
  if (!res.ok || !res.body) {
    const data = await res.json().catch(() => ({}))
    throw new Error(data.error || `Sunucu hatası (HTTP ${res.status}).`)
  }
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  let finished = false
  for (;;) {
    let chunk
    try {
      chunk = await reader.read()
    } catch {
      throw new Error(CUT)
    }
    if (chunk.done) break
    buffer += decoder.decode(chunk.value, { stream: true })
    let sep
    while ((sep = buffer.indexOf('\n\n')) >= 0) {
      const block = buffer.slice(0, sep)
      buffer = buffer.slice(sep + 2)
      const event = block.match(/^event: (.*)$/m)?.[1]
      const data = block.match(/^data: (.*)$/m)?.[1]
      if (!event || !data) continue
      if (event === 'done' || event === 'error') finished = true
      onEvent(event, JSON.parse(data))
    }
  }
  if (!finished) throw new Error(CUT)
}
