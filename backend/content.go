package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Content is the message template for one campaign.
type Content struct {
	SMS          string `json:"sms"`
	EmailSubject string `json:"email_subject"`
	EmailBody    string `json:"email_body"`
}

const (
	maxSMS          = 160
	maxEmailSubject = 80
	maxEmailBody    = 5000
)

// Personalisation variables and the user column each one is filled from.
var variables = []string{"first_name", "last_name", "city"}

var reVariable = regexp.MustCompile(`\{\{\s*([a-zA-Z_]+)\s*\}\}`)

// render replaces {{variable}} with the user's value.
func render(tmpl string, values map[string]string) string {
	return reVariable.ReplaceAllStringFunc(tmpl, func(m string) string {
		return values[reVariable.FindStringSubmatch(m)[1]]
	})
}

// validateContent returns human-readable problems (empty slice = OK).
// Lengths are measured after personalisation, using the longest value of
// every variable in the audience (maxLen), so the limit holds for every
// recipient, not just for the template as typed. Characters are Unicode
// characters: "ş" counts as one.
func validateContent(c Content, maxLen map[string]int) []string {
	issues := []string{}
	worst := map[string]string{}
	for _, v := range variables {
		worst[v] = strings.Repeat("x", maxLen[v])
	}
	check := func(label, tmpl string, limit int) {
		if strings.TrimSpace(tmpl) == "" {
			issues = append(issues, label+" boş olamaz.")
			return
		}
		for _, m := range reVariable.FindAllStringSubmatch(tmpl, -1) {
			if !contains(variables, m[1]) {
				issues = append(issues, fmt.Sprintf("%s: bilinmeyen değişken {{%s}} (kullanılabilir: first_name, last_name, city).", label, m[1]))
			}
		}
		if rest := reVariable.ReplaceAllString(tmpl, ""); strings.Contains(rest, "{{") || strings.Contains(rest, "}}") {
			issues = append(issues, label+": kapanmamış ya da hatalı {{ }} değişkeni var.")
		}
		if n := utf8.RuneCountInString(render(tmpl, worst)); n > limit {
			issues = append(issues, fmt.Sprintf("%s kişiselleştirme sonrası en uzun isimle %d karakter; sınır %d.", label, n, limit))
		}
	}
	check("SMS", c.SMS, maxSMS)
	check("E-posta konusu", c.EmailSubject, maxEmailSubject)
	check("E-posta gövdesi", c.EmailBody, maxEmailBody)
	return issues
}

// variableMaxLengths returns the longest value of each variable among the
// users matching the rule.
func variableMaxLengths(ctx context.Context, db querier, rule Rule) (map[string]int, error) {
	where, args := rule.where(0)
	var first, last, city int
	err := db.QueryRow(ctx, `SELECT coalesce(max(char_length(first_name)), 0),
		coalesce(max(char_length(last_name)), 0), coalesce(max(char_length(city)), 0)
		FROM users WHERE `+where, args...).Scan(&first, &last, &city)
	return map[string]int{"first_name": first, "last_name": last, "city": city}, err
}

// generateContent streams SMS and email copy from the LLM. emit receives
// "delta" events with streamed text and a "retry" event (with the reason)
// when the answer is rejected and a repair round starts. If the repaired
// answer still has problems, it is returned together with the issues so the
// marketer can fix it by hand; approval is blocked until they are fixed.
func generateContent(ctx context.Context, llm LLM, brief string, rule Rule, maxLen map[string]int,
	emit func(event, text string)) (Content, []string, error) {
	brief, err := checkBrief(brief)
	if err != nil {
		return Content{}, nil, err
	}
	req := LLMRequest{
		Task:   "content",
		System: contentSystemPrompt,
		User:   "<brief>\n" + brief + "\n</brief>",
		Brief:  brief,
		Rule:   rule,
	}
	var c Content
	var issues []string
	for attempt := 0; attempt < llmAttempts; attempt++ {
		if attempt > 0 {
			emit("retry", strings.Join(issues, " "))
		}
		answer, err := llm.Complete(ctx, req, func(text string) { emit("delta", text) })
		if err != nil {
			countLLM("content", "error")
			return Content{}, nil, fmt.Errorf("llm: %w", err)
		}
		c = Content{}
		if err := parseJSONAnswer(answer, &c); err != nil {
			issues = []string{err.Error()}
		} else {
			issues = validateContent(c, maxLen)
		}
		if len(issues) == 0 {
			countLLM("content", "ok")
			return c, issues, nil
		}
		countLLM("content", "invalid_output")
		req.Previous, req.Feedback = answer, strings.Join(issues, " ")
	}
	return c, issues, nil
}
