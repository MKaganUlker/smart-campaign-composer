# AI oturum kayıtları

Bu klasörde projede çalışılan Claude Code oturumlarının ham `.jsonl` kayıtları bulunur.
E-posta, bilgisayardaki kullanıcı yolu ve anahtarlar maskelenir; konuşmanın kendisi değiştirilmez.

## Paylaşılmayan hazırlık oturumları

28.12.2026'da, kod yazılmadan önce iki hazırlık oturumu kişisel Claude Code çalışma alanımda yapıldı.
Bu kayıtlar e-postalarımı ve proje dışı kişisel bilgilerimi içerdiği için paylaşılmadı. Orada yapılanlar:

- Case sayfası ve davet maili okundu, gereksinim listesi çıkarıldı.
- Backend için Go önerildi; karar vermem gereken konular soru olarak listelendi
  (kuyruk ve veritabanı, ortak hız sınırı, kopan bağlantı, izin kontrolü zamanı, SMS uzunluğu, geçersiz kural, canlı durum).
- Bu klasör ve ayrı Claude ayarı kuruldu, bu dosyanın ilk hali yazıldı.

## Prompt'ları kim yazdı

Geliştirme oturumunun başlangıç prompt'unu, benim isteğimle, kişisel çalışma alanımdaki Claude oturumu hazırladı
ve oturumu o başlattı. Bu prompt'u ben yazmadım. Kayıttaki ilk mesajda da aynı not var.

Aynı çalışma alanındaki oturum sonraki dört düzeltme turunda da çalıştı: uygulamayı temiz klonlarda denedi, bulduğu hataları listeledi
ve düzeltme mesajlarını geliştirme oturumuna gönderdi. Kayıttaki o dört mesajın başında da bu not var.
Aşağıdaki kayıtta benim yazdığım bir mesaj yok.

## Kayıtlar

- `53aabd7a-c0e9-4063-aaa1-2ff247f2b204.jsonl`: geliştirme oturumunun tamamı (ilk sürüm ve dört düzeltme turu; son ikisi aşağıdaki testin bulguları için).
  Maskelenenler: e-posta adresi, Windows kullanıcı yolu, Claude hesap ve kuruluş kimlikleri.
- `09cecb03-11b9-407e-b86b-4a4ab6ed0b1c.jsonl`: bağımsız uçtan uca test oturumu. Uygulamanın ayrı bir oturumda test edilmesini ben istedim;
  görev metnini yine hazırlık alanımdaki Claude oturumu yazdı. Bu oturum kodu değiştirmedi, yalnız rapor yazdı. Maskeleme aynıdır.
