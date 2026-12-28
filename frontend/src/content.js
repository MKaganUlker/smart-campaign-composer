// Pure helpers shared by the components (unit-tested in content.test.js).

export const LIMITS = { sms: 160, email_subject: 80 }

const VARIABLE = /\{\{\s*([a-zA-Z_]+)\s*\}\}/g

// Length after personalisation with the longest value of each variable in
// the audience: the same worst case the backend enforces. Counts Unicode
// characters, so "ş" is one character (like Go's utf8.RuneCountInString).
export function worstCaseLength(template, maxLengths) {
  const filled = template.replace(VARIABLE, (_, name) => 'x'.repeat(maxLengths?.[name] ?? 0))
  return [...filled].length
}

// Reads the (possibly unfinished) string value of `key` from a JSON text that
// is still being streamed, e.g. '{"sms":"Merhaba {{first_na' -> 'Merhaba {{first_na'.
export function partialJSONString(text, key) {
  const start = text.match(new RegExp(`"${key}"\\s*:\\s*"`))
  if (!start) return ''
  let out = ''
  for (let i = start.index + start[0].length; i < text.length; i++) {
    const ch = text[i]
    if (ch === '"') break
    if (ch !== '\\') { out += ch; continue }
    const next = text[i + 1]
    if (next === undefined) break
    if (next === 'u') {
      const hex = text.slice(i + 2, i + 6)
      if (hex.length < 4) break
      out += String.fromCharCode(parseInt(hex, 16))
      i += 5
    } else {
      out += { n: '\n', t: '\t', r: '', '"': '"', '\\': '\\', '/': '/' }[next] ?? next
      i += 1
    }
  }
  return out
}

const OPS = { eq: '=', gte: '≥', lte: '≤' }

// Human-readable Turkish label for one validated rule condition.
export function describeCondition(c) {
  switch (c.field) {
    case 'city':
      return 'Şehir: ' + (Array.isArray(c.value) ? c.value.join(', ') : c.value)
    case 'last_cart_add':
      return c.op === 'within_days' ? `Son ${c.value} günde sepete ürün ekledi` : `Son ${c.value} günde sepete ürün eklemedi`
    case 'last_purchase':
      return c.op === 'within_days' ? `Son ${c.value} günde alışveriş yaptı` : `Son ${c.value} günde alışveriş yapmadı`
    case 'total_orders':
      return `Sipariş sayısı ${OPS[c.op]} ${c.value}`
    case 'total_spent':
      return `Toplam harcama ${OPS[c.op]} ${c.value} TL`
  }
  return `${c.field} ${c.op} ${JSON.stringify(c.value)}`
}

// State of the delivery dashboard: 'loading' until the first answer,
// 'error' while polling fails, then 'live' or 'done'.
export function deliveryPhase(stats, error) {
  if (error) return 'error'
  if (!stats) return 'loading'
  return Object.values(stats).some((s) => s.queued + s.sending > 0) ? 'live' : 'done'
}

const FIELDS = ['sms', 'email_subject', 'email_body']

// True if the text differs from the last generated or saved version and
// regenerating would throw away something typed by hand.
export function isEdited(content, base) {
  const empty = FIELDS.every((k) => !content[k])
  return !empty && FIELDS.some((k) => content[k] !== base[k])
}
