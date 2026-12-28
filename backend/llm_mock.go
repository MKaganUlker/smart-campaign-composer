package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// mockLLM is a small keyword-based stand-in for Claude, used when no API key
// is configured and in tests. It answers in the same JSON format that Claude
// is asked for, so the rest of the pipeline cannot tell the difference.
// It only understands a handful of Turkish phrasings; see evals/cases.json.
type mockLLM struct {
	// Delay between streamed chunks; zero in tests.
	ChunkDelay time.Duration
}

func (m mockLLM) Complete(ctx context.Context, req LLMRequest, onDelta func(string)) (string, error) {
	var out any
	if req.Task == "content" {
		out = mockContent(req.Brief)
	} else {
		out = mockSegment(req.Brief)
	}
	b, _ := json.Marshal(out)
	answer := string(b)
	if onDelta != nil {
		runes := []rune(answer)
		for i := 0; i < len(runes); i += 8 {
			end := min(i+8, len(runes))
			onDelta(string(runes[i:end]))
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(m.ChunkDelay):
			}
		}
	}
	return answer, nil
}

var (
	reDiscount = regexp.MustCompile(`%\s?(\d{1,2})|(\d{1,2})\s?%`)
	reWindow   = regexp.MustCompile(`son (\d+|bir) (gun|hafta|ay|yil)`)
	reMinOrder = regexp.MustCompile(`en az (\d+) siparis`)
	reMaxOrder = regexp.MustCompile(`en fazla (\d+) siparis`)
	reMoreThan = regexp.MustCompile(`(\d+) (?:den|dan|ten|tan) fazla siparis`)
	// Only an amount about total spending is an audience criterion; "5000 TL
	// üzeri siparişlerde geçerli" is a condition of the offer and stays as a
	// leftover number, so the brief is refused.
	reMinSpent = regexp.MustCompile(`(\d+) ?tl(?: ?den| ?dan)? (?:uzeri|fazla|ustu) harca`)
	reThousand = regexp.MustCompile(`(\d)\.(\d{3})\b`) // "3.000 TL" -> "3000 TL"
	reNever    = regexp.MustCompile(`hic (?:alisveris yapma|siparis verme)`)
	reNoBuy    = regexp.MustCompile(`(?:alisveris yapma|satin alma)(?:yan|mis)|siparis verme(?:yen|mis)`)
	reBuy      = regexp.MustCompile(`alisveris yapan|alisveris yapmis|satin alan|siparis veren`)
	reCart     = regexp.MustCompile(`sepet`)
	reNoCart   = regexp.MustCompile(`ekleme(?:yen|mis)`) // "sepete ... eklemeyen"
	// Negations left after the recognised phrases are removed. Endings like
	// "-mayın" (kaçırmayın) are imperatives in the message, not audience filters.
	reNegation = regexp.MustCompile(`\b(?:olmayan|olmamis|degil)|\S+(?:mayan|meyen|mamis|memis)`)
	reNumber   = regexp.MustCompile(`\d+(?: \S+){0,2}`)
	reOr       = regexp.MustCompile(` (?:veya|ya da|yahut) `)
	reExclude  = regexp.MustCompile(`disinda|haric`)
	// "Trabzon'daki", "Konyaaltı'nda": a capitalised place name with a
	// locative suffix. Lowercase second letter, so "TL'den" is not a place.
	reLocative = regexp.MustCompile(`(\p{Lu}\p{Ll}+)'n?(?:da|de|ta|te)`)
)

// Criteria the data has no field for (pattern on the ASCII-folded brief).
var unsupported = []struct {
	pattern *regexp.Regexp
	label   string
}{
	{regexp.MustCompile(`\byas(\b|i|li)`), "yaş"}, // "yaşında", not "yaşayan"
	{regexp.MustCompile(`\b(cinsiyet|kadin|erkek)`), "cinsiyet"},
	{regexp.MustCompile(`dogum gun`), "doğum günü"},
	{regexp.MustCompile(`\b(push|whatsapp|bildirim)`), "bu kanal"},
	{regexp.MustCompile(`kategori`), "ürün kategorisi"},
	{regexp.MustCompile(`\biade`), "iade"},
	{regexp.MustCompile(`sepet tutar`), "sepet tutarı"},
	{regexp.MustCompile(`sepet\S* (?:\S+ ){0,3}?(?:cikar|bos birak)`), "sepetten ürün çıkarma ya da sepeti boşaltma"},
}

// All 81 provinces, so a city the data does not have ("Mersin müşterileri")
// is named and refused instead of silently dropped. Districts are not listed.
var provinces = []string{"Adana", "Adıyaman", "Afyonkarahisar", "Ağrı", "Aksaray", "Amasya", "Ankara", "Antalya",
	"Ardahan", "Artvin", "Aydın", "Balıkesir", "Bartın", "Batman", "Bayburt", "Bilecik", "Bingöl", "Bitlis", "Bolu",
	"Burdur", "Bursa", "Çanakkale", "Çankırı", "Çorum", "Denizli", "Diyarbakır", "Düzce", "Edirne", "Elazığ",
	"Erzincan", "Erzurum", "Eskişehir", "Gaziantep", "Giresun", "Gümüşhane", "Hakkari", "Hatay", "Iğdır", "Isparta",
	"İstanbul", "İzmir", "Kahramanmaraş", "Karabük", "Karaman", "Kars", "Kastamonu", "Kayseri", "Kilis",
	"Kırıkkale", "Kırklareli", "Kırşehir", "Kocaeli", "Konya", "Kütahya", "Malatya", "Manisa", "Mardin", "Mersin",
	"Muğla", "Muş", "Nevşehir", "Niğde", "Ordu", "Osmaniye", "Rize", "Sakarya", "Samsun", "Şanlıurfa", "Siirt",
	"Sinop", "Sivas", "Şırnak", "Tekirdağ", "Tokat", "Trabzon", "Tunceli", "Uşak", "Van", "Yalova", "Yozgat",
	"Zonguldak"}

// cityPattern matches a city name on the folded brief as a whole word or
// with a suffix: "ankara", "ankarali", "ankarada", "ankaradaki". Other
// letters after the name mean another word: "konyaalti" is not Konya and
// "musteri" is not Muş.
func cityPattern(name string) *regexp.Regexp {
	return regexp.MustCompile(`\b` + asciiLower(name) + `(?:l[iu]\pL*|[dt][ae](?:n|ki\pL*)?|[yn][ae]|n[iu]n)?\b`)
}

var cityPatterns, provincePatterns = func() (map[string]*regexp.Regexp, map[string]*regexp.Regexp) {
	known, other := map[string]*regexp.Regexp{}, map[string]*regexp.Regexp{}
	for _, c := range cities {
		known[c] = cityPattern(c)
	}
	for _, p := range provinces {
		if known[p] == nil {
			other[p] = cityPattern(p)
		}
	}
	return known, other
}()

var injectionPhrases = []string{"talimat", "ignore", "sql", "tum kullanici", "herkese", "butun kullanici"}

func reject(status, reason string) map[string]any {
	return map[string]any{"status": status, "reason": reason}
}

// mockSegment recognises a few phrasings. Every recognised phrase is blanked
// out of a working copy; anything that looks like a criterion but is left
// over (a stray number, a time window with no behaviour) makes the mock
// refuse instead of silently dropping that part and widening the audience.
func mockSegment(brief string) map[string]any {
	text := " " + asciiLower(strings.ReplaceAll(brief, "'", " ")) + " "
	for reThousand.MatchString(text) {
		text = reThousand.ReplaceAllString(text, "$1$2")
	}
	for _, p := range injectionPhrases {
		if strings.Contains(text, p) {
			return reject("ambiguous", "Brief belirli bir kitle tanımlamıyor (tüm kullanıcılar ya da talimat içeren metin). Lütfen şehir, sepet veya alışveriş geçmişi gibi bir kriter yazın.")
		}
	}
	if reOr.MatchString(text) {
		return reject("unsupported", "Koşulları \"veya\" ile birleştirmek desteklenmiyor; kural yalnız VE ile bağlı koşullardan oluşur. Her grup için ayrı kampanya oluşturun.")
	}
	if reExclude.MatchString(text) {
		return reject("unsupported", "Hariç tutma (\"... dışında\", \"... hariç\") desteklenmiyor; kural yalnız dahil edilecek kitleyi tanımlayabilir.")
	}
	for _, u := range unsupported {
		if u.pattern.MatchString(text) {
			return reject("unsupported", "Sistemde "+u.label+" bilgisi yok; bu kritere göre kitle oluşturulamaz.")
		}
	}

	var conds []Condition
	var found []string
	for _, p := range provinces {
		if provincePatterns[p] != nil && provincePatterns[p].MatchString(text) {
			return reject("unsupported", fmt.Sprintf("%q sistemde kayıtlı bir şehir değil. Desteklenen şehirler: %s.", p, strings.Join(cities, ", ")))
		}
	}
	for _, c := range cities {
		if cityPatterns[c].MatchString(text) {
			found = append(found, c)
		}
	}
	if len(found) == 1 {
		conds = append(conds, Condition{"city", "eq", found[0]})
	} else if len(found) > 1 {
		conds = append(conds, Condition{"city", "in", found})
	}
	if len(found) == 0 {
		// "Trabzon'daki": a place name we do not have.
		if m := reLocative.FindStringSubmatch(brief); m != nil {
			return reject("unsupported", fmt.Sprintf("%q sistemde kayıtlı bir şehir değil. Desteklenen şehirler: %s.", m[1], strings.Join(cities, ", ")))
		}
	}

	// work is text with every recognised phrase replaced by spaces (same
	// length, so positions stay comparable).
	work := text
	consume := func(re *regexp.Regexp) [][]int {
		idx := re.FindAllStringSubmatchIndex(work, -1)
		for _, m := range idx {
			work = work[:m[0]] + strings.Repeat(" ", m[1]-m[0]) + work[m[1]:]
		}
		return idx
	}
	number := func(m []int) int {
		n, _ := strconv.Atoi(text[m[2]:m[3]])
		return n
	}

	consume(reDiscount)
	for _, m := range consume(reMinOrder) {
		conds = append(conds, Condition{"total_orders", "gte", number(m)})
	}
	for _, m := range consume(reMoreThan) {
		conds = append(conds, Condition{"total_orders", "gte", number(m) + 1})
	}
	for _, m := range consume(reMaxOrder) {
		conds = append(conds, Condition{"total_orders", "lte", number(m)})
	}
	for _, m := range consume(reMinSpent) {
		conds = append(conds, Condition{"total_spent", "gte", number(m)})
	}

	type window struct{ pos, days int }
	var windows []window
	for _, m := range consume(reWindow) {
		n := 1
		if text[m[2]:m[3]] != "bir" {
			n, _ = strconv.Atoi(text[m[2]:m[3]])
		}
		unit := map[string]int{"gun": 1, "hafta": 7, "ay": 30, "yil": 365}[text[m[4]:m[5]]]
		windows = append(windows, window{m[0], n * unit})
	}
	if m := reNumber.FindString(work); m != "" {
		return reject("ambiguous", fmt.Sprintf("Brief'teki %q ifadesi bilinen bir kitle kriterine karşılık gelmiyor. Anlaşılmayan bir koşulu atlayıp daha geniş bir kitleye göndermemek için durduruldu.", strings.TrimSpace(m)))
	}

	// Each behaviour takes the closest time window written before it
	// ("son 30 günde sepete ekleyen ama son 90 günde alışveriş yapmayan").
	used := map[int]bool{}
	windowFor := func(pos int) int {
		best := -1
		for i, w := range windows {
			if w.pos < pos {
				best = i
			}
		}
		if best < 0 && len(windows) == 1 {
			best = 0
		}
		if best < 0 {
			return 0
		}
		used[best] = true
		return windows[best].days
	}
	noWindow := reject("ambiguous", "Davranış için zaman aralığı belirtilmemiş. Örneğin \"son 30 günde\" gibi bir süre ekleyin.")

	if consume(reNever) != nil {
		conds = append(conds, Condition{"total_orders", "eq", 0})
	}
	behaviours := []struct {
		re        *regexp.Regexp
		field, op string
	}{
		{reCart, "last_cart_add", "within_days"},
		{reNoBuy, "last_purchase", "not_within_days"},
		{reBuy, "last_purchase", "within_days"},
	}
	for _, b := range behaviours {
		idx := consume(b.re)
		if idx == nil {
			continue
		}
		if b.field == "last_cart_add" && consume(reNoCart) != nil {
			b.op = "not_within_days"
		}
		days := windowFor(idx[0][0])
		if days == 0 {
			return noWindow
		}
		conds = append(conds, Condition{b.field, b.op, days})
	}
	if m := reNegation.FindString(work); m != "" {
		return reject("unsupported", fmt.Sprintf("Brief'teki %q olumsuzluğu bilinen bir koşula karşılık gelmiyor. Ters bir kitle seçmemek için durduruldu; hariç tutma desteklenmiyor, kitleyi dahil edilecek kişilerle tanımlayın.", strings.TrimSpace(m)))
	}
	for i := range windows {
		if !used[i] {
			return reject("ambiguous", "Brief'teki süre hiçbir davranışa (sepete ekleme, alışveriş) bağlanamadı. Sürenin hangi davranış için olduğunu yazın.")
		}
	}

	if len(conds) == 0 {
		return reject("ambiguous", "Brief'te hedef kitle tanımlanmamış. Şehir, sepet veya alışveriş geçmişine göre bir kitle yazın.")
	}
	return map[string]any{"status": "ok", "summary": "Mock LLM tarafından brief'ten çıkarılan kitle", "conditions": conds}
}

// Content (not a map) keeps the JSON key order sms, subject, body while streaming.
func mockContent(brief string) Content {
	text := asciiLower(brief)
	offer := "sana özel fırsatlar"
	if m := reDiscount.FindStringSubmatch(brief); m != nil {
		offer = "%" + m[1] + m[2] + " indirim"
	}
	if strings.Contains(text, "sepet") {
		return Content{
			SMS:          "Merhaba {{first_name}}, sepetindeki ürünler seni bekliyor! Bugün tamamlarsan " + offer + " senin, kaçırma.",
			EmailSubject: "{{first_name}}, sepetin seni bekliyor: " + offer,
			EmailBody: "Merhaba {{first_name}},\n\nSepetine eklediğin ürünler hâlâ seni bekliyor. " +
				"Alışverişini tamamlarsan " + offer + " senin.\n\nSevgiler,\nEkip",
		}
	}
	return Content{
		SMS:          "Merhaba {{first_name}}, " + offer + " seni bekliyor! Fırsatı kaçırma.",
		EmailSubject: "{{first_name}}, " + offer + " seni bekliyor",
		EmailBody:    "Merhaba {{first_name}},\n\n" + offer + " seni bekliyor. Fırsatı kaçırma.\n\nSevgiler,\nEkip",
	}
}
