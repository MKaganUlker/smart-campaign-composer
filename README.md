# Smart Campaign Composer

Pazarlamacının doğal dille yazdığı kampanya isteğini (brief) bir hedef kitle kuralına, SMS ve e-posta metinlerine çeviren; insan onayından sonra mesajları kuyruk üzerinden sahte bir sağlayıcıya gönderip durumu canlı gösteren uçtan uca bir sistem.

Akış: **brief → kitle kuralı ve kişi sayısı → SMS/e-posta metni ekrana akarak yazılır → önizle, düzenle, onayla → kuyruk → mock sağlayıcı → canlı pano.**

Gerçek kimseye mesaj gitmez: alıcılar seed ile oluşturulan 5000 sahte kullanıcıdır, sağlayıcı da bu repodaki mock servistir.

## Kurulum

Gereken tek şey Docker.

```bash
docker compose up --build
```

- Arayüz: http://localhost:8080
- Sağlık: http://localhost:8080/health
- Metrikler (Prometheus metin biçimi): http://localhost:8080/metrics
- Mock sağlayıcı sayaçları: http://localhost:8081/stats (benzersiz teslimat, tekilleştirilen tekrar istek, kanal başına 1 saniyelik penceredeki en yüksek istek sayısı)

`.env` gerekmez. `ANTHROPIC_API_KEY` yoksa mock LLM ile uçtan uca çalışır; arayüzün sağ üstünde hangi LLM'in çalıştığı (`mock` ya da Claude model adı) görünür. İlk açılışta veritabanı şeması kurulur ve 5000 kullanıcı seed edilir. Sıfırdan başlamak için `docker compose down -v`.

### Gerçek Claude ile çalıştırma

```bash
cp .env.example .env   # ANTHROPIC_API_KEY=... satırını doldurun
docker compose up --build
```

API servisi açılışta hangi LLM'i kullandığını loglar (`LLM: mock` ya da `LLM: claude:claude-opus-5-6`). Model `ANTHROPIC_MODEL` ile değiştirilebilir.

**Gerçek Claude ile denenmedi.** Geliştirme ortamında API anahtarı yoktu; gerçek bir Claude çağrısı hiç yapılmadı ve istemlerin gerçek modelde iyi sonuç verdiği ölçülmedi (aşağıdaki Eval bölümüne bakın).

Doğrulanan kısım: `llm_claude_test.go`, Claude istemcisini (resmî Go SDK) Messages API'nin stream biçimini taklit eden yerel bir sunucuya karşı çalıştırır. İsteğin model, system istemi, `effort`, `stream` alanlarıyla gittiği, text delta'larının arayüze aktarıldığı ve tamir turunda doğrulayıcı hatasının modele geri gönderildiği bu testle kanıtlanır. Sahte sunucunun cevap biçimi elle yazıldı; gerçek API ile uyumu ve kimlik doğrulaması (SDK 2.27 anahtarı `Authorization: Bearer` başlığıyla gönderdi) gerçek bir çağrıyla doğrulanmadı.

## Testler

```bash
make test
```

Bilgisayarda Go, Node ya da make gerekmez; testler konteynerde çalışır ve kaynak kodu imaja kopyalanır (bind mount yok):

1. Frontend birim testleri (Vitest) `docker build --target web-test` sırasında çalışır.
2. Go testleri, geçici bir PostgreSQL konteynerine karşı `docker-compose.test.yml` ile çalışır. Veritabanı taklit edilmez.

make kurulu değilse:

```bash
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "$PWD:/repo" -w /repo docker:cli sh -c "apk add -q make && make test"
```

Testlerin kanıtladıkları (hepsi `backend/*_test.go` içinde):

| Davranış | Test | Nasıl ölçülüyor |
|---|---|---|
| Kanal başına saniyede en fazla 100, bütün worker'lar için ortak | `TestRateLimitIsSharedAcrossWorkers` | Birbirinden bağımsız 3 worker 300 SMS + 300 e-posta gönderir. Mock sağlayıcı her isteğin varış anını kaydeder; herhangi 1 saniyelik kayan pencerede ≤100 olmalı ve iş ~3 saniyeden kısa sürmemeli |
| Çift onay çift mesaj üretmez | `TestApproveTwiceEnqueuesEachMessageOnce` | 10 eşzamanlı onay isteği; her (kullanıcı, kanal) için tek satır |
| Worker çökmesi çift mesaj üretmez | `TestWorkerCrashAfterSendIsNotSentTwice` | Worker gönderir, sonucu yazmadan "ölür"; lease dolunca ikinci worker tekrar gönderir; sağlayıcı tekrarı anahtardan tanır, teslimat sayısı 1 kalır |
| "Kabul etti ama bağlantı koptu" çift mesaj üretmez | `TestAcceptedButConnectionDroppedIsNotSentTwice` | Sağlayıcı her mesajı ilk denemede kabul edip bağlantıyı kapatır; 50 teslimat, 50 tekilleştirilmiş tekrar |
| Rastgele hatalar altında herkes en fazla bir kez alır | `TestRandomFaultsStillDeliverEachMessageOnce` | %15 500, %10 429, %10 bağlantı kopması, gecikme; iki worker; sağlayıcı tarafında alıcı başına sayım |
| İzin gönderimden hemen önce yeniden kontrol edilir | `TestConsentIsCheckedAgainRightBeforeEachSend` | Biri onaydan sonra, biri ilk deneme başarısızken izni geri çeker; ikisine de SMS gitmez, durum `skipped` |
| Retry-After hem saniye hem HTTP tarihi | `TestRetryAfterIsHonouredInBothFormats`, `TestParseRetryAfter` | `next_attempt_at` başlıktaki süreye göre ayarlanır |
| SMS 160 / konu 80 sınırı kişiselleştirmeden sonra | `TestSMSLimitIsCheckedAfterPersonalisation`, `TestApproveRejectsSMSTooLongForLongestNameInAudience` | Kitledeki en uzun adla 161 karakter olan şablon reddedilir |
| LLM çıktısı SQL olmaz, beyaz liste dışı reddedilir | `TestValidateRuleRejectsBadRules`, `TestRuleSQLIsParameterised`, `TestSegmentRejectsUnknownJSONKeys` | |
| Desteklenmeyen/belirsiz brief anlaşılır hata verir | `TestUnsupportedOrAmbiguousBriefIsAClearError`, `TestCreateCampaignWithUnsupportedBriefIs422` | |
| Geçersiz LLM cevabı bir kez tamir edilir | `TestSegmentRepairsInvalidOutputOnce`, `TestContentGetsOneRepairRoundWhenTooLong` | |

### Eval

`backend/evals/cases.json` 33 örnek brief içerir: 13'ü için beklenen kural (iki farklı süre, "2 hafta", "bir ay", "5'ten fazla", "sepetine ürün eklemeyen", mesaj metninde "kaçırmayın" geçen brief gibi), 20'si için beklenen hata (desteklenmeyen alan, hariç tutma, "Ankara'da olmayan" / "İzmirli olmayan" / "yaşamayan" / "... değil" gibi olumsuzluklar, "veya", belirsiz istek, süresi davranışa bağlanamayan brief, "herkese", prompt injection, sistemde olmayan şehir). Hata vakalarının bir kısmı, kullanıcıya gösterilen mesajın neyi söylemesi gerektiğini de kontrol eder (ör. "Trabzon" şehrinin adını anması). `TestEval` her brief'i gerçek akıştan geçirir (istem, JSON çözme, doğrulama, tamir turu) ve başarılı kurallar için üretilen metnin sınırlara uyduğunu da kontrol eder.

**Dürüst not:** `make test` içinde eval mock LLM ile çalışır. Mock, anahtar kelime tabanlı küçük bir kural kümesidir ve bu ifadeler göz önünde tutularak yazıldı. Bu yüzden mock ile 33/33 sonucu, Claude'un kalitesini değil, mock'un kendi kurallarının ve backend doğrulamasının beklenen cevaplarla uyuştuğunu gösterir. Modelin gerçek başarısını ölçmek için:

```bash
ANTHROPIC_API_KEY=... make eval-claude
```

Bu komut gerçek ve ücretli API çağrıları yapar. **Denenmedi**, sonucu bilinmiyor.

## Mimari

```
            ┌──────────── PostgreSQL ────────────┐
            │ users · campaigns · messages (kuyruk) · rate_limits │
            └───────▲───────────────────▲────────┘
                    │                   │
Tarayıcı ──HTTP──▶ api (Go) ──▶ LLM (mock | Claude)
 (Vue 3)  ◀─SSE── │  · brief → kural → kitle sayısı
                  │  · metin üretimi (stream)
                  │  · onay: içerik doğrulama + kuyruğa alma
                  │  · /health · /metrics
                                        │
              worker × 2 (Go) ──HTTP──▶ provider (Go, mock)
               claim → hız slotu → izin kontrolü → gönder → sonucu yaz
```

- **Tek Go binary, üç rol:** `app api`, `app worker`, `app provider`. Hepsi `backend/` içindeki tek `main` paketinde.
- **PostgreSQL hem veri hem kuyruk.** `messages` tablosunun her satırı bir (kampanya, kullanıcı, kanal) mesajıdır; `UNIQUE (campaign_id, user_id, channel)` aynı mesajın aynı kişiye iki kez kuyruğa girmesini engeller.
- **Frontend** Vue 3 + Vite; derlenen dosyaları API servisi sunar (ayrı web sunucusu yok).

### Bir mesajın yaşamı

```
queued ──claim (lease)──▶ sending ──200──▶ sent
                            │──500 / 429 / zaman aşımı / bağlantı koptu ──▶ queued (next_attempt_at ileride)
                            │──kalıcı hata (4xx) ya da 8. deneme ──▶ failed
                            └──izin geri çekilmiş ──▶ skipped
```

1. **Claim:** `FOR UPDATE SKIP LOCKED` ile bir mesaj alınır, 30 saniyelik lease verilir, `attempts` artırılır. Worker ölürse lease dolar ve mesaj başka worker'a geçer.
2. **Hız slotu:** `rate_limits` tablosunda kanal başına "bir sonraki boş gönderim anı" tutulur. Her gönderim tek bir `UPDATE ... RETURNING` ile sıradaki slotu alır ve o ana kadar bekler. Slotlar eşit aralıklıdır (100/s için ~10,5 ms), bu yüzden hiçbir 1 saniyelik pencereye 100'den fazla gönderim sığmaz. Worker eklemek kapasiteyi artırır ama sınırı aşamaz.
3. **İzin ve içerik**, slot beklemesinden sonra, HTTP çağrısından hemen önce veritabanından yeniden okunur. Mesaj kişiselleştirilir; gerçek metin yine sınır kontrolünden geçer.
4. **Gönderim:** her mesajın sabit bir idempotency anahtarı vardır: `campaign-<id>-user-<id>-<kanal>`. Bütün denemeler ve bütün worker'lar aynı anahtarı kullanır; sağlayıcı aynı anahtarı ikinci kez teslim etmez. Çökme ve kopan bağlantı bu sayede zararsızdır.
5. **Sonuç** `WHERE attempts = <bu deneme>` koşuluyla yazılır; lease'i dolmuş yavaş bir worker, mesajı devralan worker'ın sonucunu ezemez.
6. **Retry:** 429'da `Retry-After` (saniye ya da HTTP tarihi) uygulanır; diğer geçici hatalarda üstel geri çekilme (1 s, 2 s, 4 s … en fazla 60 s, ±%20 jitter). En fazla 8 deneme.

### LLM katmanı

- Hem kitle hem metin için LLM'den **tek bir JSON nesnesi** istenir. Cevap katı çözülür (bilinmeyen anahtar = hata).
- **Kitle kuralı**, AND ile bağlı koşullardan oluşur ve beyaz listeye göre doğrulanır: alanlar `city`, `last_cart_add`, `last_purchase`, `total_orders`, `total_spent`; her alanın izinli operatörleri ve değer aralıkları vardır; şehir adları veritabanındaki şehirlerle eşleşmek zorundadır. SQL'deki sütun adları koddaki sabit haritadan gelir, değerler bind parametresidir. LLM metni SQL'e hiç girmez.
- Model `unsupported` ya da `ambiguous` diyebilir (ör. yaş, cinsiyet, kategori, iade; hariç tutma; "veya"; listede olmayan şehir; kitle tanımı yok; zaman aralığı yok; "herkese"). İstem, brief'in ifade edilemeyen bir parçası varsa o parçayı atıp daha geniş bir kitle döndürmek yerine `unsupported` demesini açıkça ister. Bu cevaplar tamir edilmeden kullanıcıya 422 ve açıklama olarak döner. Boş kural (tüm kullanıcılar) her durumda reddedilir.
- **Mock LLM** aynı ilkeyle çalışır: tanıdığı her ifadeyi (şehir, süre, sepet, alışveriş, sipariş sayısı, harcama, indirim oranı) metinden "tüketir"; geriye anlamadığı bir sayı ya da hiçbir davranışa bağlanamayan bir süre kalırsa kitle üretmek yerine durur. Her davranış kendinden önce yazılan süreyi alır ("son 30 günde sepete ekleyen ama son 90 günde alışveriş yapmayan").
- Geçersiz cevap (JSON değil, beyaz liste dışı, sınırı aşan metin) **bir kez** doğrulayıcının hata mesajıyla modele geri gönderilir. İkinci cevap da geçersizse kitle için anlaşılır bir hata, metin için ise sorunlarıyla birlikte düzenlenebilir taslak döner; onay düğmesi sorunlar düzelene kadar kapalıdır.
- Brief güvenilmeyen girdidir: `<brief>` etiketleri arasında verilir, istem içindeki talimatların izlenmemesini söyler; asıl koruma yine backend doğrulamasıdır. Boş, 2000 karakterden uzun ya da geçerli UTF-8 olmayan brief reddedilir.
- **Uzunluk:** SMS ≤160, e-posta konusu ≤80 karakter, **kişiselleştirmeden sonra**. Onayda her değişken kitledeki en uzun değeriyle (en uzun ad, soyad, şehir) doldurularak ölçülür; gönderimde de gerçek metin tekrar ölçülür. Arayüzdeki sayaç aynı en kötü durumu gösterir. Karakter = Unicode karakter ("ş" bir karakter).
- Değişkenler: `{{first_name}}`, `{{last_name}}`, `{{city}}`. Bilinmeyen ya da kapanmamış değişken hata verir.

### API

| Yöntem | Yol | Açıklama |
|---|---|---|
| POST | `/api/campaigns` | `{"brief": "..."}` → kural, özet, kitle sayıları (toplam, SMS izinli, e-posta izinli). Desteklenmeyen/belirsiz brief: 422 |
| GET | `/api/campaigns` | Son kampanyalar |
| GET | `/api/info` | Çalışan LLM: `{"llm": "mock"}` ya da `{"llm": "claude:<model>"}` |
| GET | `/api/campaigns/{id}` | Kampanya, kitle, değişkenlerin en uzun değerleri, kanal başına canlı durum |
| POST | `/api/campaigns/{id}/generate` | SSE: `delta`, `retry`, `done`, `error` |
| POST | `/api/campaigns/{id}/approve` | Son (düzenlenmiş) içerik; idempotent, tekrar çağrı `already_approved: true` |
| GET | `/health`, `/metrics` | Sağlık ve Prometheus metrikleri |

Mock sağlayıcı: `POST /send` (`Idempotency-Key` başlığı zorunlu), `GET /stats`, `GET /health`. Hata oranları `MOCK_ERROR_PERCENT`, `MOCK_429_PERCENT`, `MOCK_DROP_PERCENT`, `MOCK_MAX_DELAY_MS` ile ayarlanır (varsayılan 5, 5, 2, 200).

### Seed verisi

5000 kullanıcı, sabit tohumla (her temiz kurulumda aynı kullanıcılar; tarihler kurulum anına göre hesaplanır): ad, soyad, e-posta, telefon, 10 şehirden biri, SMS izni (~%70), e-posta izni (~%80), son sepete ekleme ve son alışveriş tarihleri (bazıları boş), sipariş sayısı, toplam harcama.

## Bilinen sınırlamalar

- **Gerçek Claude ile hiç çalıştırılmadı.** Ne uygulama yolu ne `make eval-claude` denendi; istemlerin gerçek modelde verdiği sonuç bilinmiyor. İstemci kodu yalnız sahte bir Messages API sunucusuna karşı test edildi.
- **Mock LLM** yalnız birkaç Türkçe kalıbı anlar; tanımadığı sayı, süre ve olumsuzluklarda kitle üretmek yerine durur, bu yüzden makul ama farklı yazılmış brief'leri de reddedebilir. Eval'in mock ile geçmesi Claude hakkında bir şey söylemez (yukarıya bakın).
- **Mock, tanımadığı sıfatları sessizce yok sayar.** "İstanbul'daki sadık müşterilere teşekkür" için kural yalnız `city = İstanbul` olur; "sadık" düşer. Mock'ta bunun için kalıp eklenmedi, çünkü bu tür kelimelerin listesi sonsuzdur. Bu yüzden onaydan önce kural ve alıcı sayısı gösterilir; kitleyi pazarlamacı kontrol eder. Claude istemi bu sıfatlar ("sadık", "aktif", "değerli", "VIP") için "ambiguous" cevabı ister. Bu vaka eval setine eklenmedi: mock onu geçemez ve `make test` mock ile çalışır. Gerçek modelin bu kurala uyup uymadığı denenmedi.
- Kitle kuralı yalnız AND destekler; OR, hariç tutma ve ürün/kategori bazlı kriterler yok.
- SMS uzunluğu Unicode karakter olarak sayılır. Gerçek operatörlerdeki GSM-7/UCS-2 segment kuralları (Türkçe karakterle 70 karakterlik segmentler) modellenmedi.
- Hız sınırı, ağ gecikmesindeki oynamaya karşı %5 payla uygulanır; 100/s ayarında efektif hız ~95/s'dir. Sınır gönderim anında garanti edilir; sağlayıcının saydığı varış anları testte ölçülmüştür (diskli veritabanıyla 96-98/s) ama ağ ve veritabanı gecikmesine bağlıdır. Slot satırı asenkron commit ile yazılır; PostgreSQL çökerse son birkaç milisaniyenin slotları bir kez daha dağıtılabilir.
- Mock sağlayıcı tekilleştirme hafızasını bellekte tutar; sağlayıcı yeniden başlarsa bu hafıza kaybolur. Gerçek bir sağlayıcı idempotency anahtarı desteklemiyorsa durum sorgulama gibi başka bir yol gerekir.
- Son (8.) deneme "bağlantı koptu" ile biterse mesaj `failed` olur ama sağlayıcı onu aslında teslim etmiş olabilir; bu belirsiz durum ayrıca işaretlenmiyor.
- İzin, HTTP çağrısından hemen önce okunur; çağrı sürerken (milisaniyeler) geri çekilen izin yakalanamaz.
- Onaydan sonra kampanya durdurulamaz ya da iptal edilemez. Kimlik doğrulama yok.
- Kitle sayısı taslak anında gösterilir; onay o andaki eşleşen kullanıcıları kuyruğa alır (arada veri değiştiyse sayı farklı olabilir).
- Canlı pano saniyede bir sorgulama (polling) ile güncellenir. LLM sayaçları (`scc_llm_requests_total`) API sürecine özeldir ve yeniden başlatmada sıfırlanır.
- Frontend için yalnız yardımcı fonksiyonların birim testleri var; tarayıcı uçtan uca testi `make test`e dahil değil (geliştirme sırasında Playwright ile bir kez elle denendi).
- Bonuslar (zamanlanmış gönderim, A/B, kullanıcı diline göre içerik, CI) yapılmadı.

## AI kullanımı

Bu kod Claude Code ile bir oturumda yazıldı. O oturumu yönlendiren görev metni, adayın isteğiyle başka bir Claude oturumu tarafından hazırlandı. Oturum kayıtları `ai-sessions/` klasöründedir. Önemli kararlar ve nedenleri `DECISIONS.md` içindedir.
