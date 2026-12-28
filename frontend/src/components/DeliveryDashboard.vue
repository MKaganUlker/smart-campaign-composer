<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from '../api.js'
import { deliveryPhase } from '../content.js'

const props = defineProps({ campaignId: { type: Number, required: true } })
const stats = ref(null)
const error = ref('')
const retrying = ref(false)
const retryNote = ref('')
let timer = null

const STATES = [
  { key: 'sent', label: 'Gönderildi' },
  { key: 'sending', label: 'Gönderiliyor' },
  { key: 'queued', label: 'Kuyrukta' },
  { key: 'skipped', label: 'Atlandı (izin geri çekildi)' },
  { key: 'failed', label: 'Başarısız' },
]
const TITLES = {
  loading: '(yükleniyor…)',
  error: '(bağlantı hatası, yeniden deneniyor)',
  live: '(canlı, saniyede bir yenilenir)',
  done: '(tamamlandı)',
}
const channels = computed(() => (stats.value ? [['sms', 'SMS'], ['email', 'E-posta']] : []))
const total = (s) => s.sent + s.sending + s.queued + s.skipped + s.failed
const phase = computed(() => deliveryPhase(stats.value, error.value))
const failed = computed(() => (stats.value ? stats.value.sms.failed + stats.value.email.failed : 0))

async function poll() {
  try {
    stats.value = (await api.getCampaign(props.campaignId)).stats
    error.value = ''
    if (phase.value === 'done') stopPolling()
  } catch (e) {
    error.value = e.message // keep polling; the next tick may succeed
  }
}
function startPolling() {
  stopPolling()
  timer = setInterval(poll, 1000)
  poll()
}
function stopPolling() {
  clearInterval(timer)
  timer = null
}

// Puts failed messages back in the queue. The server uses the same
// idempotency key and checks consent again, so a second click is harmless.
async function retryFailed() {
  // Two clicks in the same moment both fire before the button is disabled;
  // the second would overwrite the note with "0 mesaj".
  if (retrying.value) return
  retrying.value = true
  retryNote.value = ''
  try {
    const res = await api.retryFailed(props.campaignId)
    retryNote.value = `${res.requeued} mesaj yeniden kuyruğa alındı.`
    startPolling()
  } catch (e) {
    error.value = e.message
  } finally {
    retrying.value = false
  }
}

onMounted(startPolling)
onUnmounted(stopPolling)
</script>

<template>
  <section class="card">
    <h2>4. Gönderim durumu <span class="muted">{{ TITLES[phase] }}</span></h2>
    <div v-for="[ch, name] in channels" :key="ch" class="channel">
      <div class="row">
        <strong>{{ name }}</strong>
        <span class="muted">
          <template v-if="phase === 'live'">son 1 sn: {{ stats[ch].sent_last_second }} mesaj · </template>
          {{ stats[ch].retrying }} yeniden denemede
        </span>
      </div>
      <div class="bar">
        <div v-for="s in STATES" :key="s.key" :class="['seg', s.key]"
             :style="{ width: total(stats[ch]) ? (100 * stats[ch][s.key]) / total(stats[ch]) + '%' : '0' }" />
      </div>
      <div class="legend">
        <span v-for="s in STATES" :key="s.key"><i :class="['dot', s.key]" />{{ s.label }}: {{ stats[ch][s.key] }}</span>
      </div>
      <p v-if="stats[ch].maybe_delivered" class="notice">
        {{ stats[ch].maybe_delivered }} mesaj başarısız ya da atlandı görünüyor ama teslim edilmiş olabilir:
        bir denemede sağlayıcıdan cevap gelmedi (zaman aşımı ya da kopan bağlantı).
        Bu kişilere başka bir yoldan yeniden göndermek çift mesaj olabilir.
      </p>
    </div>
    <div v-if="phase === 'done' && failed > 0" class="row end">
      <span class="muted">Aynı idempotency anahtarıyla gönderilir; sağlayıcıya ulaşmış olanlar tekrar teslim edilmez, izin yeniden kontrol edilir.</span>
      <button :disabled="retrying" @click="retryFailed">{{ retrying ? 'Kuyruğa alınıyor…' : `Başarısızları yeniden gönder (${failed})` }}</button>
    </div>
    <p v-if="retryNote" class="muted">{{ retryNote }}</p>
    <p v-if="error" class="error">{{ error }}</p>
  </section>
</template>
