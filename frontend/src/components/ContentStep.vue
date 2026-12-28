<script setup>
import { ref, computed, onMounted } from 'vue'
import { api, streamGenerate } from '../api.js'
import { LIMITS, worstCaseLength, partialJSONString, isEdited } from '../content.js'

const props = defineProps({ campaign: { type: Object, required: true } })
const emit = defineEmits(['approved'])

const content = ref({ ...props.campaign.content })
// Last complete text from the server (saved draft or finished generation).
// Edits are kept in the browser only; regenerating asks before dropping them.
let base = { ...props.campaign.content }
const streaming = ref(false)
const notice = ref('')
const error = ref('')
const serverIssues = ref([])
const approving = ref(false)

const smsLength = computed(() => worstCaseLength(content.value.sms, props.campaign.max_lengths))
const subjectLength = computed(() => worstCaseLength(content.value.email_subject, props.campaign.max_lengths))

// Same limits as the backend; the backend check on approval is the one that counts.
const localIssues = computed(() => {
  const list = []
  if (!content.value.sms.trim()) list.push('SMS boş.')
  if (!content.value.email_subject.trim()) list.push('E-posta konusu boş.')
  if (!content.value.email_body.trim()) list.push('E-posta gövdesi boş.')
  if (smsLength.value > LIMITS.sms) list.push(`SMS en uzun isimle ${smsLength.value} karakter (sınır ${LIMITS.sms}).`)
  if (subjectLength.value > LIMITS.email_subject) list.push(`Konu en uzun isimle ${subjectLength.value} karakter (sınır ${LIMITS.email_subject}).`)
  return list
})

const sample = { first_name: 'Ayşe', last_name: 'Yılmaz', city: 'İstanbul' }
const preview = (t) => t.replace(/\{\{\s*([a-zA-Z_]+)\s*\}\}/g, (m, name) => sample[name] ?? m)

async function generate() {
  if (isEdited(content.value, base) &&
      !window.confirm('Elle yaptığınız değişiklikler silinip metin yeniden üretilecek. Devam edilsin mi?')) return
  const before = { ...content.value }
  streaming.value = true
  notice.value = ''
  error.value = ''
  serverIssues.value = []
  content.value = { sms: '', email_subject: '', email_body: '' }
  let raw = ''
  let finished = false
  try {
    await streamGenerate(props.campaign.id, (event, data) => {
      if (event === 'delta') {
        raw += data.text
        for (const key of ['sms', 'email_subject', 'email_body']) content.value[key] = partialJSONString(raw, key)
      } else if (event === 'retry') {
        notice.value = 'Modelin ilk cevabı doğrulamadan geçmedi (' + data.text + ') Yeniden üretiliyor…'
        raw = ''
      } else if (event === 'done') {
        content.value = data.content
        base = { ...data.content }
        serverIssues.value = data.issues ?? []
        finished = true
      } else if (event === 'error') {
        error.value = data.error
      }
    })
  } catch (e) {
    error.value = e.message
  } finally {
    // A cut or failed stream leaves half a text: never offer it for approval.
    // Put back what was there before (saved draft or own edits).
    if (!finished) {
      content.value = before
      if (before.sms) error.value += ' Önceki metin geri yüklendi.'
    }
    streaming.value = false
  }
}

// Server feedback (issues, "İçerik geçersiz.") describes the text as it was;
// once the user edits it, it no longer applies.
function onEdit() {
  serverIssues.value = []
  error.value = ''
}

async function approve() {
  approving.value = true
  error.value = ''
  try {
    const res = await api.approve(props.campaign.id, content.value)
    emit('approved', res.campaign)
  } catch (e) {
    error.value = e.message
    serverIssues.value = e.issues ?? []
  } finally {
    approving.value = false
  }
}

onMounted(() => {
  if (!content.value.sms) generate()
})
</script>

<template>
  <section class="card">
    <div class="row">
      <h2>3. Mesajlar</h2>
      <button class="secondary" :disabled="streaming" @click="generate">{{ streaming ? 'Yazılıyor…' : 'Yeniden üret' }}</button>
    </div>
    <p v-if="notice" class="notice">{{ notice }}</p>

    <label for="sms">SMS
      <span :class="['counter', { over: smsLength > LIMITS.sms }]">{{ smsLength }} / {{ LIMITS.sms }}</span>
    </label>
    <textarea id="sms" v-model="content.sms" rows="3" :readonly="streaming" @input="onEdit" />
    <p class="preview" v-if="content.sms">Önizleme: {{ preview(content.sms) }}</p>

    <label for="email-subject">E-posta konusu
      <span :class="['counter', { over: subjectLength > LIMITS.email_subject }]">{{ subjectLength }} / {{ LIMITS.email_subject }}</span>
    </label>
    <input id="email-subject" v-model="content.email_subject" :readonly="streaming" @input="onEdit" />
    <p class="preview" v-if="content.email_subject">Önizleme: {{ preview(content.email_subject) }}</p>

    <label for="email-body">E-posta gövdesi</label>
    <textarea id="email-body" v-model="content.email_body" rows="7" :readonly="streaming" @input="onEdit" />
    <div class="preview body" v-if="content.email_body">Önizleme:<br />{{ preview(content.email_body) }}</div>

    <p class="muted">Sayaçlar, bu kitledeki en uzun ad, soyad ve şehirle kişiselleştirme sonrası uzunluğu gösterir.
      Değişkenler: <code v-pre>{{first_name}}</code> <code v-pre>{{last_name}}</code> <code v-pre>{{city}}</code></p>

    <ul v-if="!streaming && (localIssues.length || serverIssues.length)" class="error">
      <li v-for="i in [...new Set([...localIssues, ...serverIssues])]" :key="i">{{ i }}</li>
    </ul>
    <p v-if="error" class="error">{{ error }}</p>

    <div class="row end">
      <button :disabled="streaming || approving || localIssues.length > 0" @click="approve">
        {{ approving ? 'Onaylanıyor…' : `Onayla ve gönder (${campaign.audience.sms} SMS, ${campaign.audience.email} e-posta)` }}
      </button>
    </div>
  </section>
</template>
