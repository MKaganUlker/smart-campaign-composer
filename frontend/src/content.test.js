import { test, expect } from 'vitest'
import { worstCaseLength, partialJSONString, describeCondition, deliveryPhase, isEdited } from './content.js'

test('length is measured with the longest names, not the placeholder', () => {
  const tmpl = 'x'.repeat(140) + '{{first_name}}'
  expect(tmpl.length).toBe(154)
  expect(worstCaseLength(tmpl, { first_name: 20 })).toBe(160)
  expect(worstCaseLength('{{ city }}!', { city: 9 })).toBe(10)
})

test('Turkish characters count once', () => {
  expect(worstCaseLength('şğüİ', {})).toBe(4)
})

test('reads unfinished string values from a streamed JSON', () => {
  expect(partialJSONString('{"sms":"Merhaba {{first_na', 'sms')).toBe('Merhaba {{first_na')
  expect(partialJSONString('{"sms":"a\\"b","email_subject":"Ko', 'email_subject')).toBe('Ko')
  expect(partialJSONString('{"sms":"a\\"b"', 'sms')).toBe('a"b')
  expect(partialJSONString('{"email_body":"x\\ny\\u00e7', 'email_body')).toBe('x\nyç')
  expect(partialJSONString('{"sms', 'sms')).toBe('')
})

test('describes rule conditions in Turkish', () => {
  expect(describeCondition({ field: 'last_purchase', op: 'not_within_days', value: 30 })).toBe('Son 30 günde alışveriş yapmadı')
  expect(describeCondition({ field: 'city', op: 'in', value: ['Ankara', 'İzmir'] })).toBe('Şehir: Ankara, İzmir')
})

test('dashboard phase is not "done" before the first answer or on error', () => {
  expect(deliveryPhase(null, '')).toBe('loading')
  expect(deliveryPhase(null, 'Sunucuya ulaşılamadı.')).toBe('error')
  const s = (queued, sending) => ({ sms: { queued, sending }, email: { queued: 0, sending: 0 } })
  expect(deliveryPhase(s(3, 0), 'x')).toBe('error')
  expect(deliveryPhase(s(3, 0), '')).toBe('live')
  expect(deliveryPhase(s(0, 1), '')).toBe('live')
  expect(deliveryPhase(s(0, 0), '')).toBe('done')
})

test('detects hand edits compared to the last generated text', () => {
  const base = { sms: 'a', email_subject: 'b', email_body: 'c' }
  expect(isEdited({ ...base }, base)).toBe(false)
  expect(isEdited({ ...base, email_body: 'c!' }, base)).toBe(true)
  expect(isEdited({ sms: '', email_subject: '', email_body: '' }, base)).toBe(false)
})
