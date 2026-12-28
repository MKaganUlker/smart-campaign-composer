package main

import (
	"context"
	"strings"
	"testing"
)

var longNames = map[string]int{"first_name": 20, "last_name": 12, "city": 9}

func validEmail(sms string) Content {
	return Content{SMS: sms, EmailSubject: "Merhaba {{first_name}}", EmailBody: "Gövde"}
}

func TestSMSLimitIsCheckedAfterPersonalisation(t *testing.T) {
	// 140 + placeholder: 154 characters as typed, 160 with a 20-character name.
	ok := validEmail(strings.Repeat("x", 140) + "{{first_name}}")
	if issues := validateContent(ok, longNames); len(issues) != 0 {
		t.Fatalf("160 characters after personalisation must be accepted, got %v", issues)
	}
	// One more character: 155 as typed (looks fine), 161 for the longest name.
	tooLong := validEmail(strings.Repeat("x", 141) + "{{first_name}}")
	if issues := validateContent(tooLong, longNames); len(issues) == 0 {
		t.Fatal("SMS that exceeds 160 characters for the longest name must be rejected")
	}
}

func TestEmailSubjectLimitIsCheckedAfterPersonalisation(t *testing.T) {
	c := Content{SMS: "ok", EmailSubject: strings.Repeat("y", 61) + "{{first_name}}", EmailBody: "b"}
	if issues := validateContent(c, longNames); len(issues) == 0 {
		t.Fatal("subject of 81 characters after personalisation must be rejected")
	}
}

func TestTurkishCharactersCountAsOneCharacter(t *testing.T) {
	c := validEmail(strings.Repeat("ş", 160))
	if issues := validateContent(c, longNames); len(issues) != 0 {
		t.Fatalf("160 Turkish characters are 160 characters, got %v", issues)
	}
}

func TestContentRejectsUnknownOrBrokenVariables(t *testing.T) {
	for _, sms := range []string{"Kodun: {{coupon_code}}", "Merhaba {{first_name", "Merhaba first_name}}", ""} {
		if issues := validateContent(validEmail(sms), longNames); len(issues) == 0 {
			t.Errorf("expected an issue for SMS %q", sms)
		}
	}
}

func TestRenderFillsVariables(t *testing.T) {
	got := render("Merhaba {{ first_name }} {{last_name}}, {{city}}", map[string]string{
		"first_name": "Ayşe", "last_name": "Kaya", "city": "İzmir"})
	if got != "Merhaba Ayşe Kaya, İzmir" {
		t.Fatalf("got %q", got)
	}
}

func TestMockContentForExampleBriefIsValid(t *testing.T) {
	var deltas strings.Builder
	c, issues, err := generateContent(context.Background(), mockLLM{}, exampleBrief, longNames,
		func(event, text string) {
			if event == "delta" {
				deltas.WriteString(text)
			}
		})
	if err != nil || len(issues) != 0 {
		t.Fatalf("err=%v issues=%v", err, issues)
	}
	if !strings.Contains(c.SMS, "%30") || deltas.Len() == 0 {
		t.Fatalf("expected streamed content mentioning the discount, got %+v", c)
	}
}

func TestContentGetsOneRepairRoundWhenTooLong(t *testing.T) {
	long := `{"sms":"` + strings.Repeat("x", 170) + `","email_subject":"Konu","email_body":"Gövde"}`
	good := `{"sms":"Kısa SMS {{first_name}}","email_subject":"Konu","email_body":"Gövde"}`
	llm := &scriptedLLM{answers: []string{long, good}}
	var events []string
	c, issues, err := generateContent(context.Background(), llm, "brief", longNames,
		func(event, text string) { events = append(events, event) })
	if err != nil || len(issues) != 0 || c.SMS != "Kısa SMS {{first_name}}" {
		t.Fatalf("c=%+v issues=%v err=%v", c, issues, err)
	}
	if !strings.Contains(llm.requests[1].Feedback, "160") {
		t.Fatalf("repair request must say what was wrong, got %q", llm.requests[1].Feedback)
	}
	if !contains(events, "retry") {
		t.Fatalf("UI must be told that the stream restarts, events: %v", events)
	}
}

func TestMockSMSDoesNotRepeatItself(t *testing.T) {
	for _, brief := range []string{exampleBrief, "Son 7 günde alışveriş yapan Ankara kullanıcılarına %10 indirim"} {
		c := mockContent(brief)
		if strings.Count(c.SMS, "seni bekliyor") > 1 {
			t.Errorf("repeated phrase in SMS: %q", c.SMS)
		}
	}
}
