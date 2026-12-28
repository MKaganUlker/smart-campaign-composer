package main

import (
	"context"
	"encoding/json"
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
	reDays     = regexp.MustCompile(`son (\d+) gun`)
	reMinOrder = regexp.MustCompile(`en az (\d+) siparis`)
	reMinSpent = regexp.MustCompile(`(\d+) tl(?:'?den)? (?:uzeri|fazla)`)
	reDiscount = regexp.MustCompile(`%\s?(\d{1,2})|(\d{1,2})\s?%`)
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
}

var injectionPhrases = []string{"talimat", "ignore", "sql", "tum kullanici", "herkese", "butun kullanici"}

func mockSegment(brief string) map[string]any {
	text := " " + asciiLower(strings.ReplaceAll(brief, "'", " ")) + " "
	for _, p := range injectionPhrases {
		if strings.Contains(text, p) {
			return map[string]any{"status": "ambiguous",
				"reason": "Brief belirli bir kitle tanımlamıyor (tüm kullanıcılar ya da talimat içeren metin). Lütfen şehir, sepet veya alışveriş geçmişi gibi bir kriter yazın."}
		}
	}
	for _, u := range unsupported {
		if u.pattern.MatchString(text) {
			return map[string]any{"status": "unsupported",
				"reason": "Sistemde " + u.label + " bilgisi yok; bu kritere göre kitle oluşturulamaz."}
		}
	}

	var conds []Condition
	var found []string
	for _, c := range cities {
		if strings.Contains(text, " "+asciiLower(c)) {
			found = append(found, c)
		}
	}
	if len(found) == 1 {
		conds = append(conds, Condition{"city", "eq", found[0]})
	} else if len(found) > 1 {
		conds = append(conds, Condition{"city", "in", found})
	}

	days := 0
	if m := reDays.FindStringSubmatch(text); m != nil {
		days, _ = strconv.Atoi(m[1])
	}
	mentionsCart := strings.Contains(text, "sepet")
	noPurchase := regexp.MustCompile(`(alisveris yapma|satin alma|siparis verme)(yan|mis|mamis)`).MatchString(text)
	purchase := !noPurchase && regexp.MustCompile(`(alisveris yapan|satin alan|siparis veren)`).MatchString(text)
	neverPurchased := strings.Contains(text, "hic alisveris yapmamis") || strings.Contains(text, "hic siparis vermemis")

	if (mentionsCart || ((noPurchase || purchase) && !neverPurchased)) && days == 0 {
		return map[string]any{"status": "ambiguous",
			"reason": "Davranış için zaman aralığı belirtilmemiş. Örneğin \"son 30 günde\" gibi bir süre ekleyin."}
	}
	if mentionsCart {
		conds = append(conds, Condition{"last_cart_add", "within_days", days})
	}
	switch {
	case neverPurchased:
		conds = append(conds, Condition{"total_orders", "eq", 0})
	case noPurchase:
		conds = append(conds, Condition{"last_purchase", "not_within_days", days})
	case purchase:
		conds = append(conds, Condition{"last_purchase", "within_days", days})
	}
	if m := reMinOrder.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		conds = append(conds, Condition{"total_orders", "gte", n})
	}
	if m := reMinSpent.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		conds = append(conds, Condition{"total_spent", "gte", n})
	}

	if len(conds) == 0 {
		return map[string]any{"status": "ambiguous",
			"reason": "Brief'te hedef kitle tanımlanmamış. Şehir, sepet veya alışveriş geçmişine göre bir kitle yazın."}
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
			SMS:          "Merhaba {{first_name}}, sepetindeki ürünler seni bekliyor! Bugün " + offer + " seni bekliyor, kaçırma.",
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
