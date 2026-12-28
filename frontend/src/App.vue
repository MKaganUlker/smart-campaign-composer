<script setup>
import { ref, onMounted } from 'vue'
import { api } from './api.js'
import { describeCondition } from './content.js'
import BriefStep from './components/BriefStep.vue'
import ContentStep from './components/ContentStep.vue'
import DeliveryDashboard from './components/DeliveryDashboard.vue'

const campaigns = ref([])
const campaign = ref(null)
const llm = ref('')
const error = ref('')

async function refreshList() {
  try {
    campaigns.value = await api.listCampaigns()
  } catch (e) {
    error.value = 'Kampanya listesi alınamadı: ' + e.message
  }
}
async function open(id) {
  error.value = ''
  try {
    campaign.value = await api.getCampaign(id)
  } catch (e) {
    error.value = `Kampanya #${id} açılamadı: ` + e.message
  }
}
function show(c) {
  campaign.value = c
  refreshList()
}

onMounted(async () => {
  refreshList()
  llm.value = (await api.info().catch(() => ({ llm: '' }))).llm
})
</script>

<template>
  <header>
    <h1>Smart Campaign Composer</h1>
    <span class="muted">Brief → kitle → mesajlar → onay → gönderim</span>
    <span v-if="llm" :class="['llm', { mock: llm === 'mock' }]">
      LLM: {{ llm === 'mock' ? 'mock (API anahtarı yok)' : llm.replace('claude:', 'Claude · ') }}
    </span>
  </header>
  <div class="layout">
    <aside>
      <button class="secondary wide" @click="campaign = null; error = ''">+ Yeni kampanya</button>
      <ul>
        <li v-for="c in campaigns" :key="c.id">
          <button :class="['item', { active: campaign?.id === c.id }]" :aria-current="campaign?.id === c.id"
                  :title="c.brief" @click="open(c.id)">
            <span :class="['badge', c.status]">{{ c.status === 'draft' ? 'taslak' : 'onaylı' }}</span>
            #{{ c.id }} {{ c.brief }}
          </button>
        </li>
      </ul>
    </aside>

    <main>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <BriefStep v-if="!campaign" :llm="llm" @created="show" />
      <template v-else>
        <section class="card">
          <h2>2. Kitle</h2>
          <p class="brief">“{{ campaign.brief }}”</p>
          <div class="chips">
            <span v-for="(c, i) in campaign.rule.conditions" :key="i" class="chip">{{ describeCondition(c) }}</span>
          </div>
          <div class="numbers">
            <div><b>{{ campaign.audience.total }}</b><span>kişi kurala uyuyor</span></div>
            <div><b>{{ campaign.audience.sms }}</b><span>SMS izni var</span></div>
            <div><b>{{ campaign.audience.email }}</b><span>e-posta izni var</span></div>
          </div>
          <p v-if="campaign.audience.total === 0" class="error">Bu kurala uyan kullanıcı yok. Yeni bir brief deneyin.</p>
        </section>
        <ContentStep v-if="campaign.status === 'draft' && campaign.audience.total > 0" :key="campaign.id"
                     :campaign="campaign" @approved="show" />
        <DeliveryDashboard v-if="campaign.status === 'approved'" :key="campaign.id" :campaign-id="campaign.id" />
      </template>
    </main>
  </div>
</template>

<style>
* { box-sizing: border-box; }
body { margin: 0; font-family: system-ui, sans-serif; background: #f5f6f8; color: #1d2330; }
header { display: flex; gap: 16px; align-items: baseline; padding: 14px 24px; background: #1d2330; color: #fff; }
header h1 { font-size: 18px; margin: 0; }
.llm { margin-left: auto; font-size: 12px; padding: 2px 8px; border-radius: 4px; background: #12b76a33; }
.llm.mock { background: #fdb02233; }
.layout { display: grid; grid-template-columns: 280px minmax(0, 1fr); gap: 20px; padding: 20px 24px; max-width: 1200px; }
aside { min-width: 0; }
aside ul { list-style: none; padding: 0; margin: 12px 0; }
aside button.item { display: block; width: 100%; text-align: left; background: none; color: inherit; padding: 8px;
  font-size: 13px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
aside button.item:hover, aside button.item.active { background: #e3e7ee; }
button:focus-visible { outline: 2px solid #3056d3; outline-offset: 2px; }
main { display: flex; flex-direction: column; gap: 16px; min-width: 0; }
.card { background: #fff; border-radius: 10px; padding: 18px 20px; box-shadow: 0 1px 3px #0001; }
.card h2 { font-size: 16px; margin: 0 0 8px; }
.row { display: flex; justify-content: space-between; align-items: center; gap: 12px; }
.row.end { justify-content: flex-end; margin-top: 12px; }
textarea, input { width: 100%; padding: 8px 10px; border: 1px solid #c8cdd6; border-radius: 6px; font: inherit; margin: 4px 0 10px; }
label { display: flex; justify-content: space-between; font-weight: 600; font-size: 13px; margin-top: 6px; }
button { background: #3056d3; color: #fff; border: 0; border-radius: 6px; padding: 8px 14px; font: inherit; cursor: pointer; }
button:disabled { opacity: .5; cursor: not-allowed; }
button.secondary { background: #e3e7ee; color: #1d2330; }
button.link { background: none; color: #3056d3; padding: 0; }
button.wide { width: 100%; }
.muted { color: #6b7385; font-size: 13px; font-weight: normal; }
.error { color: #b42318; background: #fef3f2; border-radius: 6px; padding: 8px 12px 8px 28px; font-size: 14px; }
p.error { padding-left: 12px; }
.notice { color: #8a5a00; background: #fff7e0; border-radius: 6px; padding: 8px 12px; font-size: 14px; }
.counter { font-weight: normal; color: #6b7385; }
.counter.over { color: #b42318; font-weight: 700; }
.preview { font-size: 13px; color: #4a5568; margin: -4px 0 8px; overflow-wrap: anywhere; }
.preview.body { white-space: pre-line; background: #f5f6f8; border-radius: 6px; padding: 8px 10px; }
.brief { font-style: italic; color: #4a5568; }
.chips { display: flex; flex-wrap: wrap; gap: 6px; }
.chip { background: #e8eefc; color: #23409a; padding: 4px 10px; border-radius: 999px; font-size: 13px; }
.numbers { display: flex; gap: 32px; margin-top: 14px; }
.numbers b { display: block; font-size: 24px; }
.numbers span { color: #6b7385; font-size: 13px; }
.badge { font-size: 11px; padding: 1px 6px; border-radius: 4px; margin-right: 4px; background: #e3e7ee; }
.badge.approved { background: #d1fadf; color: #05603a; }
.channel { margin: 12px 0 18px; }
.bar { display: flex; height: 14px; border-radius: 7px; overflow: hidden; background: #eef0f4; margin: 6px 0; }
.seg { transition: width .4s; }
.sent { background: #12b76a; } .sending { background: #53b1fd; } .queued { background: #d0d5dd; }
.skipped { background: #fdb022; } .failed { background: #f04438; }
.legend { display: flex; flex-wrap: wrap; gap: 14px; font-size: 13px; }
.dot { display: inline-block; width: 10px; height: 10px; border-radius: 50%; margin-right: 5px; }
code { background: #eef0f4; padding: 1px 4px; border-radius: 4px; }
@media (max-width: 700px) {
  header { flex-wrap: wrap; padding: 12px 16px; }
  .layout { grid-template-columns: minmax(0, 1fr); padding: 12px; gap: 12px; }
  aside ul { max-height: 160px; overflow-y: auto; }
  .numbers { gap: 16px; flex-wrap: wrap; }
  .row { flex-wrap: wrap; }
}
</style>
