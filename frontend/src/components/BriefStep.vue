<script setup>
import { ref } from 'vue'
import { api } from '../api.js'

defineProps({ llm: { type: String, default: '' } })
const emit = defineEmits(['created'])
const EXAMPLE = "Son 30 günde sepetine ürün ekleyip alışveriş yapmayan İstanbul'daki kullanıcılara %30 indirim hatırlatması gönder. Samimi ama kısa olsun."

const brief = ref('')
const loading = ref(false)
const error = ref('')

async function submit() {
  loading.value = true
  error.value = ''
  try {
    emit('created', await api.createCampaign(brief.value))
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <section class="card">
    <h2>1. Kampanya isteği</h2>
    <p class="muted">
      Ne istediğini doğal dille yaz.
      {{ llm === 'mock' ? 'Mock LLM (anahtar kelime tabanlı, Claude değil)' : 'Claude' }}
      bundan bir kitle kuralı çıkarır; kural backend'de doğrulanır.
    </p>
    <textarea v-model="brief" rows="4" maxlength="2000" placeholder="Örn: Son 30 günde sepetine ürün ekleyip alışveriş yapmayan İstanbul'daki kullanıcılara..." />
    <div class="row">
      <button class="link" @click="brief = EXAMPLE">Örnek brief'i doldur</button>
      <button :disabled="loading || !brief.trim()" @click="submit">
        {{ loading ? 'Kitle çıkarılıyor…' : 'Kitleyi çıkar' }}
      </button>
    </div>
    <p v-if="error" class="error">{{ error }}</p>
  </section>
</template>
