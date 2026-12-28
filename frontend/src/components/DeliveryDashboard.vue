<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from '../api.js'

const props = defineProps({ campaignId: { type: Number, required: true } })
const stats = ref(null)
const error = ref('')
let timer = null

const STATES = [
  { key: 'sent', label: 'Gönderildi' },
  { key: 'sending', label: 'Gönderiliyor' },
  { key: 'queued', label: 'Kuyrukta' },
  { key: 'skipped', label: 'Atlandı (izin geri çekildi)' },
  { key: 'failed', label: 'Başarısız' },
]
const channels = computed(() => (stats.value ? [['sms', 'SMS'], ['email', 'E-posta']] : []))
const total = (s) => s.sent + s.sending + s.queued + s.skipped + s.failed
const pending = computed(() => stats.value && Object.values(stats.value).some((s) => s.queued + s.sending > 0))

async function poll() {
  try {
    stats.value = (await api.getCampaign(props.campaignId)).stats
    error.value = ''
    if (!pending.value) clearInterval(timer)
  } catch (e) {
    error.value = e.message
  }
}

onMounted(() => {
  timer = setInterval(poll, 1000) // before the first poll, so poll() can stop it
  poll()
})
onUnmounted(() => clearInterval(timer))
</script>

<template>
  <section class="card">
    <h2>4. Gönderim durumu <span class="muted">{{ pending ? '(canlı, saniyede bir yenilenir)' : '(tamamlandı)' }}</span></h2>
    <div v-for="[ch, name] in channels" :key="ch" class="channel">
      <div class="row">
        <strong>{{ name }}</strong>
        <span class="muted">son 1 sn: {{ stats[ch].sent_last_second }} mesaj · {{ stats[ch].retrying }} yeniden denemede</span>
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
    <p v-if="error" class="error">{{ error }}</p>
  </section>
</template>
