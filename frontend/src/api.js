// Thin wrappers around the backend API.

async function request(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = new Error(data.error || `HTTP ${res.status}`)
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
}

// POST /generate answers with Server-Sent Events. EventSource only supports
// GET, so the stream is read with fetch and parsed here.
export async function streamGenerate(id, onEvent) {
  const res = await fetch(`/api/campaigns/${id}/generate`, { method: 'POST' })
  if (!res.ok || !res.body) {
    const data = await res.json().catch(() => ({}))
    throw new Error(data.error || `HTTP ${res.status}`)
  }
  const reader = res.body.getReader()
  const decoder = new TextDecoder()
  let buffer = ''
  for (;;) {
    const { done, value } = await reader.read()
    if (done) break
    buffer += decoder.decode(value, { stream: true })
    let sep
    while ((sep = buffer.indexOf('\n\n')) >= 0) {
      const block = buffer.slice(0, sep)
      buffer = buffer.slice(sep + 2)
      const event = block.match(/^event: (.*)$/m)?.[1]
      const data = block.match(/^data: (.*)$/m)?.[1]
      if (event && data) onEvent(event, JSON.parse(data))
    }
  }
}
