# Kararlar

Bu belge, kodu yazan Claude Code oturumunda verilen kararları; bakılan alternatifleri ve nedenleri listeler. Hazırlık oturumundan gelen iki öneri (yalnız PostgreSQL; mesaj başına sabit idempotency anahtarı) ayrıca belirtildi; bunlar onaylanmış kararlar olarak değil, tartılacak öneriler olarak gelmişti.

## 1. Tek Go binary, üç rol

- **Karar:** `app api`, `app worker`, `app provider` aynı imajdan çalışır; kod tek `main` paketinde, ~10 dosya.
- **Alternatifler:** Ayrı servisler/modüller, `internal/` paket katmanları, ayrı web sunucusu (nginx).
- **Neden:** Kodu az dosyada ve tek yerde okumak kolay; bir build, bir imaj. Frontend'i de API servisi sunuyor, CORS ve ek konteyner yok. Bedeli: paket sınırı olmadığı için disiplin isimlendirme ve dosya ayrımına kalıyor.

## 2. Veri ve kuyruk için yalnız PostgreSQL (hazırlık oturumunun önerisi, kabul edildi)

- **Karar:** Kullanıcılar, kampanyalar, mesaj kuyruğu ve hız sınırı durumu PostgreSQL'de.
- **Alternatifler:** Redis (kuyruk + hız sınırı), RabbitMQ/NATS, Redis Streams.
- **Neden:** Onay, kampanya durumunu değiştirmek ve mesajları kuyruğa almak tek transaction'da atomik olur; "kuyruğa girdi ama kampanya onaylanmadı" gibi ara durum yok. `FOR UPDATE SKIP LOCKED` birden çok worker'ın çakışmadan iş almasını sağlar. Mesaj durumu ile kuyruk aynı satır olduğu için pano için ek senkronizasyon gerekmez. Tek bağımlılık, anlatması kolay. **Bedeli:** Saniyede 200 mesaj için fazlasıyla yeterli, ama milyonlarca mesaj/gün ölçeğinde ayrı bir kuyruk ve bölümleme gerekir; mesaj başına birkaç sorgu yapılıyor.

## 3. Kitle kuralı: AND'li koşul listesi ve beyaz liste

- **Karar:** LLM `{"conditions":[{"field","op","value"}]}` üretir. `validateRule` alanı, operatörü, değer tipini ve aralığını kontrol eder, şehri veritabanındaki şehirlere eşler. `Rule.where` sütun adını sabit haritadan alır, değerleri bind parametresi yapar.
- **Alternatifler:** LLM'e SQL yazdırıp kısıtlamak; AND/OR ağacı; serbest alan adları.
- **Neden:** LLM metninin SQL'e hiç girmemesi en basit güvenlik garantisi. Düz AND listesi hem modelin üretmesi hem insanın arayüzde okuması için kolay. **Bedeli:** OR ve hariç tutma yok (README sınırlamalar).
- Boş koşul listesi (tüm kullanıcılar) reddedilir: yanlış anlaşılmış bir brief'in herkese mesaj göndermesi en pahalı hata.

## 4. LLM çıktısını güvenilir yapmak: katı JSON + doğrulama + tek tamir turu

- **Karar:** İstem tek bir JSON nesnesi ister; backend nesneyi ayıklar (``` çitlerini tolere eder), bilinmeyen anahtarları reddederek çözer ve doğrular. Geçersizse doğrulayıcının hata mesajı ve önceki cevap modele bir kez geri verilir.
- **Alternatifler:** API'nin structured outputs / tool use özelliği; sınırsız tekrar; hiç tekrar yapmamak.
- **Neden:** Backend doğrulaması her durumda gerekli (şema doğru olsa bile değer yanlış olabilir: bilinmeyen şehir, 161 karakter). Kullanılan Go SDK belgelerinde structured outputs bağlaması gösterilmediği için oturumda tahminle kod yazmak yerine istem + doğrulama seçildi; ileride eklenebilir ve doğrulama yine kalır. Tek tamir turu çoğu biçim hatasını düzeltir; daha fazlası kullanıcıyı bekletir.
- Model `unsupported` / `ambiguous` dediğinde **tamir yapılmaz**: modeli "bir şey üret" diye zorlamak, uydurma kitleye iter. Kullanıcı açıklamayı görür ve brief'i düzeltir.

## 5. Brief güvenilmeyen girdi

- **Karar:** Brief `<brief>` etiketleri içinde verilir, istem içindeki talimatları izlememesi söylenir; uzunluk (2000) ve UTF-8 kontrol edilir.
- **Neden:** İstem talimatı tek başına güvence değildir; asıl koruma, çıktının yalnız beyaz listedeki kurala dönüşebilmesi. Prompt injection en kötü ihtimalle geçerli ama istenmeyen bir kural üretebilir; bu yüzden kural ve kişi sayısı onaydan önce insana gösterilir.
- UTF-8 kontrolü, Windows terminalinden gönderilen bozuk karakterli bir brief'in sessizce yanlış kurala (İstanbul'un düşmesi) dönüştüğü görülünce eklendi.

## 6. Karakter sınırı kişiselleştirmeden sonra, kitledeki en uzun değerle

- **Karar:** Onayda her değişken, kitledeki en uzun değeriyle doldurulup ölçülür. Gönderimde gerçek metin tekrar ölçülür (aşarsa `failed`, normalde hiç olmamalı). Arayüz sayacı aynı en kötü durumu gösterir. Sayım Unicode karakter üzerinden.
- **Alternatifler:** Şablonu olduğu gibi saymak (`{{first_name}}` 14 karakter); sabit bir "ad en fazla N karakter" varsayımı; gönderimde kesmek; alıcı başına farklı metin.
- **Neden:** Şablonu saymak hem fazla (kısa isimlerde) hem eksik (uzun isimlerde) sonuç verir. Kitledeki gerçek en uzun değer, sınırın her alıcı için tutacağını garanti eder. Kesmek, onaylanmamış bir metin göndermek demektir. GSM-7/UCS-2 segmentleri kapsam dışı bırakıldı (case "160 karakter" diyor).

## 7. Mesaj başına sabit idempotency anahtarı (hazırlık oturumunun önerisi, kabul edildi)

- **Karar:** Anahtar `campaign-<id>-user-<id>-<kanal>`; bütün denemelerde ve bütün worker'larda aynı. Sağlayıcı aynı anahtarı ikinci kez teslim etmez, ilk mesaj kimliğini döner.
- **Alternatifler:** Deneme başına yeni anahtar; gönderimden önce veritabanına "gönderildi" yazıp hiç tekrar etmemek (en fazla bir kez); belirsiz durumda sağlayıcıya durum sorgusu.
- **Neden:** "Kabul etti ama bağlantı koptu" ve "gönderdi ama sonucu yazamadan çöktü" durumlarında worker mesajın gidip gitmediğini bilemez. En fazla bir kez yaklaşımı mesaj kaybeder; deneme başına yeni anahtar çift mesaj üretir. En az bir kez gönderip sağlayıcıda tekilleştirmek ikisini de çözer. Anahtar mesaj satırının id'si yerine iş anlamından türetildi: "aynı kampanya, aynı kişi, aynı kanal" tam olarak "aynı mesaj" demek. **Varsayım:** Gerçek sağlayıcı idempotency anahtarını destekliyor (çoğu e-posta/SMS API'si destekler); desteklemiyorsa durum sorgusu gerekir.

## 8. Lease ve fencing ile çökme kurtarma

- **Karar:** Claim, `locked_until` ile 30 saniyelik lease verir ve `attempts`'i artırır. Süresi dolan `sending` satırları yeniden alınabilir. Sonuç `WHERE attempts = <bu deneme>` ile yazılır.
- **Alternatifler:** HTTP çağrısı boyunca transaction ve satır kilidi tutmak; advisory lock; ayrı bir "heartbeat".
- **Neden:** HTTP çağrısı sırasında transaction açık tutmak bağlantı havuzunu tüketir ve kilitler uzar. Lease basit ve çökme durumunda kendiliğinden iyileşir; `attempts` aynı zamanda fencing token olduğu için geç kalan worker'ın yazması etkisiz kalır.

## 9. Ortak hız sınırı: veritabanında "sonraki boş slot", eşit aralık, %5 pay

- **Karar:** `rate_limits` tablosunda kanal başına tek satır. Her gönderim tek bir `UPDATE ... RETURNING` ile sıradaki slotu alır, veritabanı saatine göre ne kadar bekleyeceğini öğrenir ve bekler. Slot aralığı `1s / limit × 1,05`.
- **Alternatifler:** Takvim saniyesi başına sayaç (sabit pencere); Redis token bucket; her worker'a `limit / worker sayısı` vermek; sağlayıcının 429'larına güvenmek.
- **Neden:** Sabit pencere iki saniyenin sınırında 1 saniye içinde 200 gönderime izin verir. Worker başına pay, worker sayısı değişince bozulur ve dışarıdan yapılandırma ister. Tek satırlık slot zamanlayıcısı bütün süreçler arasında ortaktır, eşit aralık sayesinde kayan pencerede de sınırı korur ve tek saat (veritabanı saati) kullanır. **%5 pay:** ilk ölçümde, slotlar tam 10 ms aralıklıyken, sağlayıcı tarafında bazen 101 istek görüldü; slot alma ile isteğin varması arasındaki birkaç milisaniyelik oynama yeterliydi. Gerçek sağlayıcı da varışa göre sayacağı için pay bırakıldı.
- **Bulgu (diskli veritabanı):** Test veritabanı tmpfs üzerindeyken sağlayıcıda ~96/s ölçülüyordu; disk üzerinde (compose'taki gibi) 104-105/s ölçüldü. Neden: `UPDATE` satırı commit'in diske yazılması bitene kadar kilitli tutar, bütün göndericiler bu yazmanın arkasında sıraya girer ve slotlarını değişken gecikmeyle alır; geç kalanlarla zamanında gidenler aynı saniyeye sıkışır. **Karar:** Slot transaction'ı `SET LOCAL synchronous_commit = off` ile çalışır (yalnız bu transaction; kuyruk ve sonuç yazımları normal commit'tir). Test veritabanı da artık tmpfs kullanmaz, aynı sorunu yakalasın diye. **Alternatifler:** Payı büyütmek (sorunu gizler, gecikmeye bağlı kalır); slotu mutlak zaman olarak dönüp uygulama saatine göre beklemek (veritabanı ve worker saatlerinin aynı olmasını gerektirir). **Bedel:** PostgreSQL çökerse son birkaç milisaniyenin slotları bir kez daha dağıtılabilir; bu kısa bir aşım riskidir, çift mesaj değildir.
- **Bulgu:** Go'nun `http.Transport`'u `Idempotency-Key` başlıklı istekleri tekrar oynatılabilir sayar ve yeniden kullanılan bağlantı koptuğunda isteği **kendiliğinden yeniden gönderir**. Bu, hız sınırlayıcıyı atlıyordu (hata enjeksiyonlu testte pencere başına 107 istek). İstek gövdesi `GetBody` olmadan verilerek bu otomatik tekrar kapatıldı; her deneme sınırlayıcıdan ve kayıttan geçer.

## 10. Retry stratejisi

- **Karar:** 429: `Retry-After` uygulanır (saniye ya da HTTP tarihi; geçmiş tarih "hemen"); başlık yoksa geri çekilme. 5xx, zaman aşımı, kopan bağlantı: üstel geri çekilme 1 s'den 60 s'ye, ±%20 jitter. Diğer 4xx: kalıcı hata, tekrar yok. En fazla 8 deneme, sonra `failed`.
- **Neden:** Jitter, aynı anda hata alan mesajların aynı anda geri gelmesini önler. Tekrarlar da hız sınırlayıcıdan geçer, böylece retry fırtınası sınırı aşamaz.

## 11. İzin iki kez kontrol edilir

- **Karar:** Onayda yalnız izinli kullanıcılar kuyruğa alınır; worker her denemede, hız slotunu bekledikten sonra ve HTTP çağrısından hemen önce izni veritabanından yeniden okur. İzin yoksa `skipped`.
- **Neden:** Onay ile gönderim arasında (kuyruk beklemesi, retry geri çekilmesi) izin geri çekilebilir. Kontrolü slot beklemesinden sonra yapmak, aradaki boşluğu birkaç milisaniyeye indirir.

## 12. Çift onay

- **Karar:** Onay, kampanya satırını `FOR UPDATE` ile kilitler; yalnız `draft` → `approved` geçişi mesaj ekler. Ayrıca `UNIQUE (campaign_id, user_id, channel)` + `ON CONFLICT DO NOTHING`. İkinci onay 200 ve `already_approved: true` döner.
- **Alternatifler:** İkinci onaya 409 dönmek; istemci tarafında düğmeyi kilitlemek.
- **Neden:** Çift tıklama ya da ağ tekrarı kullanıcı hatası değildir; aynı sonucu dönmek istemciyi basitleştirir. Kısıt, kod hatasına karşı ikinci savunma.

## 13. Canlı izleme ve stream

- **Karar:** Metin üretimi Server-Sent Events ile akar (POST olduğu için `fetch` ile okunur). Gönderim panosu saniyede bir `GET /api/campaigns/{id}` sorgular. Metrikler Prometheus metin biçiminde, kuyruk sayıları veritabanından.
- **Alternatifler:** Pano için SSE/WebSocket; LISTEN/NOTIFY.
- **Neden:** Pano verisi zaten veritabanında ve saniyelik güncelleme yeterli; polling en az kodla doğru sonuç verir. Kuyruk metrikleri veritabanından geldiği için bütün worker süreçlerini kapsar.

## 14. Mock LLM ve eval

- **Karar:** Mock LLM anahtar kelime tabanlı; Claude'a sorulan JSON biçiminde cevap verir, böylece istem dışındaki bütün akış (çözme, doğrulama, tamir, stream) testte gerçek kodla çalışır. Eval seti `backend/evals/cases.json`; `make test` içinde mock ile, `make eval-claude` ile gerçek modelle çalışır.
- **Neden:** Testler anahtarsız çalışmalı. Mock'un eval'i geçmesi modelin kalitesini kanıtlamaz; bu README'de açıkça yazıyor.
- **Ek karar (bağımsız denemeden sonra):** İlk mock, tanımadığı parçaları sessizce atıyordu: "İstanbul dışındaki" için `city = İstanbul`, "3 kez iade" için bütün İstanbul, iki farklı süre için tek süre. Bu, case'in en çok kaçınılması gereken hatası (uydurma, daha geniş kitle). Mock artık tanıdığı ifadeleri metinden çıkarır ve geriye anlamadığı bir sayı ya da davranışa bağlanamayan bir süre kalırsa durur; hariç tutma, "veya" ve listede olmayan şehir için ayrı ve anlaşılır mesaj verir. Alternatif olarak mock'u daha "akıllı" yapmak (her ifadeyi anlamaya çalışmak) düşünüldü; ama mock'un görevi gerçek modelin yerine geçmek değil, akışı anahtarsız çalıştırmak. Emin olmadığında reddetmek, yanlış kişiye mesaj göndermekten ucuz. Aynı kurallar Claude istemine de açıkça yazıldı. Tamir döngüsü ve kötü model davranışı (uydurma alan, `sql` anahtarı, JSON olmayan cevap) ayrıca senaryolu sahte LLM ile test edildi.
- **Ek karar (olumsuzluk):** Mock "Ankara'da olmayan" için `city = Ankara`, "sepetine ürün eklemeyen" için "sepete ekleyen" seçiyordu, yani tam ters kitleyi. Tek tek kalıp eklemek yerine genel kural seçildi: tanınan olumsuz ifadeler ("alışveriş yapmayan", "sepete eklemeyen", "hiç sipariş vermemiş") kendi koşullarına dönüşür; bunlar metinden çıkarıldıktan sonra geriye "olmayan", "değil" ya da -mayan/-meyen/-mamış/-memiş ile biten bir kelime kalırsa brief reddedilir. "Kaçırmayın" gibi emir kipleri (-mayın) bu kalıba girmez, çünkü mesaj metninde geçmeleri doğaldır. Alternatif, olumsuzlukları hariç tutma koşuluna çevirmekti; ama kural modeli yalnız dahil etmeyi destekler (bkz. hariç tutma) ve bu yeni bir koşul türü demek. Tanımadığı sıfatlar ("sadık") ise mock'ta hâlâ düşer. Bu, README'de sınırlama olarak yazıldı; Claude istemine bu sıfatlar için "ambiguous" kuralı eklendi.

## 15. Model ve istek ayarları

- **Karar:** Varsayılan `claude-opus-5-6`, `effort: low`, streaming, `ANTHROPIC_MODEL` ile değiştirilebilir. `refusal` ve `max_tokens` duruş nedenleri hata sayılır.
- **Alternatifler:** Daha ucuz Sonnet/Haiku.
- **Neden:** Kullanılan SDK rehberinin varsayılanı Opus 5.6; görev kısa ve yapılandırılmış olduğu için düşük effort. Maliyet önemliyse model değişkenle değiştirilir; eval-claude ile karşılaştırılabilir (denenmedi).

## 16. Testler gerçek PostgreSQL'e karşı

- **Karar:** Go testleri geçici bir PostgreSQL konteynerine karşı çalışır; kuyruk, kilit ve hız sınırı davranışı taklit edilmez. Mock sağlayıcı testlerde süreç içinde çalışır ve teslimatları sayar.
- **Neden:** `SKIP LOCKED`, lease, `UNIQUE` ve slot zamanlayıcısı ancak gerçek veritabanında anlamlı test edilir. Sağlayıcı tarafında saymak, "çift mesaj yok" iddiasını worker'ın kendi kayıtlarından bağımsız kanıtlar.

## Uçtan uca test bulgularından sonra (17-22)

Aday uygulamayı ayrı bir oturuma uçtan uca test ettirdi. Bulguların düzeltilmesini isteyen mesajı, adayın isteğiyle çalışan başka bir Claude oturumu yazdı. Mesajdan gelen yönlendirmeler ("mesaj satırında bir işaret, yeni durum makinesi yok", "`ADD COLUMN IF NOT EXISTS`", "düzenlemeleri kaydet ya da en azından sormadan silme; basit olanı seç") aşağıda ayrıca belirtildi. Kalan seçimler kodu yazan oturumundur.

## 17. İstek gövdesi JSON çözülmeden önce kontrol edilir

- **Karar:** `decodeBody` gövdeyi en fazla 1 MB okur, baytların geçerli UTF-8 olduğunu çözmeden önce kontrol eder, çözdükten sonra metin alanlarında NUL arar; ikisinde de 400 döner. Sunucu hataları loglanır, istemciye genel bir Türkçe mesaj gider.
- **Alternatifler:** Yalnız brief'i çözdükten sonra kontrol etmek (eski hâli); NUL'u sessizce silmek.
- **Neden:** `encoding/json` bozuk baytı U+FFFD'ye çevirir; çözdükten sonra yapılan UTF-8 kontrolü hep geçer. Bu yüzden CP1254 ile gönderilen "İstanbul" şehri düşüyor ve daha geniş kitle seçiliyordu. Var olan birim test fonksiyonu doğrudan çağırdığı için bunu göremiyordu; yeni test HTTP üzerinden. NUL'u silmek, kullanıcının gönderdiğinden farklı bir metni onaylamak olurdu.

## 18. "Teslim edilmiş olabilir" işareti

- **Karar:** `messages.maybe_delivered` sütunu. İstek gönderildikten sonra zaman aşımı ya da kopan bağlantıyla biten her deneme işareti koyar, işaret silinmez. Lease'i dolmuş bir `sending` satırını devralan claim de işaret koyar: önceki worker'ın nerede çöktüğü bilinmez, isteği göndermiş olabilir. Bu, gönderimden önce çökmüş worker'ları da işaretler; işaret temkinli tarafta kalır. `failed` ya da `skipped` olup işareti olan mesajlar pano ve `/metrics`'te ayrı sayılır. Bağlantı hiç kurulamadıysa (`dial` hatası) işaret konmaz. Sütunu "mesaj satırında bir işaret" önerisi belirledi.
- **Alternatifler:** Yeni bir durum (`uncertain`) eklemek; sağlayıcıya durum sorgusu.
- **Neden:** Yeni durum, kuyruk sorgularını ve durum geçişlerini değiştirirdi. İşaret yalnız gösterimi etkiler. Mock sağlayıcıda durum sorgusu yok; gerçek sağlayıcıda varsa doğru çözüm odur.

## 19. Başarısızları elle yeniden gönderme

- **Karar:** `POST /api/campaigns/{id}/retry-failed` ve panoda düğme. Yalnız o an `failed` olan satırlar `queued` olur ve `retry_from = attempts` ile yeni bir 8 denemelik hak alır. Gönderim yolu değişmez.
- **Alternatifler:** `attempts`'i sıfırlamak; deneme sınırını kaldırmak ya da çok uzatmak; `skipped` mesajları da kuyruğa almak.
- **Neden:** `attempts` aynı zamanda fencing token'dır (bkz. 8). Sıfırlansa, lease'i çok önce dolmuş bir worker'ın eski deneme numarası tekrar geçerli olabilirdi; ayrı sütun bunu önler. Sınırsız deneme, kalıcı bir sorunda kuyruğu sonsuza kadar meşgul eder; arızanın bittiğine insan karar verir. `skipped` bir izin kararıdır, yeniden gönderilmez. Tıklama çift olsa da güvenlidir: ikinci çağrı `failed` satır bulmaz, anahtar aynıdır ve sağlayıcı tekrarı teslim etmez.
- **Şema değişikliği:** iki sütun da `ALTER TABLE ... ADD COLUMN IF NOT EXISTS` ile eklenir (mesajın isteği). Böylece var olan veritabanı volume'üyle kurulum da açılır. Ayrı bir migration aracı eklenmedi.

## 20. Düzenlenen metin

- **Karar:** "Yeniden üret", elle değiştirilmiş metni silmeden önce onay ister. Yarıda kesilen ya da hata veren üretimde önceki metin geri konur. Akış `done` olmadan bittiyse istemci bunu hata sayar, tamamlanmamış metin onaylanamaz. Düzenlemeler sunucuya kaydedilmez.
- **Alternatifler:** Taslak içeriği kaydeden bir endpoint (ör. `PUT /api/campaigns/{id}/content`) ve otomatik kayıt.
- **Neden:** Mesaj "basit olanı seç" diyordu. Kaydetme yeni bir endpoint, kayıt zamanlaması ve çakışma sorusu getirir. Onay sormak, veri kaybının sessiz olmasını önler ve tek satırdır. Yenilemede kaybolma README'de sınırlama olarak yazıldı.

## 21. Süreç başına bağlantı havuzu: 8

- **Karar:** `DB_MAX_CONNS`, varsayılan 8.
- **Alternatifler:** pgx varsayılanı (CPU sayısı kadar); PgBouncer.
- **Neden:** 12 CPU'lu makinede 10 worker PostgreSQL'in 100 bağlantısını tüketti. Bir gönderici bağlantıyı yalnız kısa sorgular için tutar; 3 worker'ın tek 8'lik havuzu paylaştığı hız testi yine 97/s ölçtü. Ayrı bir bağlantı havuzlayıcı yeni bir servis olurdu.

## 22. Mock'ta yer adları ve tutarlar

- **Karar:** Mock 81 il adını bilir; veride olmayan bir il geçerse brief adıyla reddedilir. Şehir yalnız tam kelime ya da bilinen bir ekle ("-lı/-lu", "-da/-de/-daki", "-ya", "-nın") eşleşir. Tutar yalnız "harca-" ile birlikteyse toplam harcama sayılır, binlik ayırıcı ("3.000") okunur. "Sepet tutarı" ve "sepetten çıkarma / boşaltma" desteklenmeyen kriter olarak adlandırılır. "Sipariş vermeyen" tanınır.
- **Alternatifler:** İlçe listesi eklemek; her tutar ifadesi için kalıp yazmak.
- **Neden:** Mesaj "mock'u sonsuz kalıba çevirme, emin olmadığında reddetsin" diyordu. İl listesi sonludur ve en sık hatayı (şehrin düşmesi) kapatır. İlçeler ve diğer düşen nitelikler README'de sınırlama olarak yazıldı. Eşleşmeyen tutar, var olan "artan sayı varsa reddet" kuralına takılır; yeni bir kural gerekmez.
