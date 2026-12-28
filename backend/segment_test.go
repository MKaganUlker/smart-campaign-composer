package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func mustRule(t *testing.T, s string) Rule {
	t.Helper()
	var r Rule
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestValidateRuleAcceptsExampleBrief(t *testing.T) {
	r := mustRule(t, `{"conditions":[
		{"field":"city","op":"eq","value":"istanbul"},
		{"field":"last_cart_add","op":"within_days","value":30},
		{"field":"last_purchase","op":"not_within_days","value":30}]}`)
	got, err := validateRule(r)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Conditions[0].Value != "İstanbul" {
		t.Errorf("city should be normalised to the canonical name, got %v", got.Conditions[0].Value)
	}
}

func TestValidateRuleRejectsBadRules(t *testing.T) {
	cases := map[string]string{
		"no conditions":      `{"conditions":[]}`,
		"unknown field":      `{"conditions":[{"field":"age","op":"gte","value":30}]}`,
		"unknown operator":   `{"conditions":[{"field":"city","op":"like","value":"%"}]}`,
		"unknown city":       `{"conditions":[{"field":"city","op":"eq","value":"Atlantis"}]}`,
		"sql in value":       `{"conditions":[{"field":"city","op":"eq","value":"İstanbul' OR 1=1 --"}]}`,
		"sql in field":       `{"conditions":[{"field":"city; DROP TABLE users","op":"eq","value":"İstanbul"}]}`,
		"zero days":          `{"conditions":[{"field":"last_purchase","op":"within_days","value":0}]}`,
		"too many days":      `{"conditions":[{"field":"last_purchase","op":"within_days","value":5000}]}`,
		"days as string":     `{"conditions":[{"field":"last_purchase","op":"within_days","value":"30"}]}`,
		"fractional days":    `{"conditions":[{"field":"last_purchase","op":"within_days","value":1.5}]}`,
		"in needs a list":    `{"conditions":[{"field":"city","op":"in","value":"İstanbul"}]}`,
		"negative orders":    `{"conditions":[{"field":"total_orders","op":"gte","value":-1}]}`,
		"duplicate field+op": `{"conditions":[{"field":"city","op":"eq","value":"Ankara"},{"field":"city","op":"eq","value":"İzmir"}]}`,
	}
	for name, js := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := validateRule(mustRule(t, js)); err == nil {
				t.Fatalf("expected an error for %s", js)
			}
		})
	}
}

func TestRuleSQLIsParameterised(t *testing.T) {
	r, err := validateRule(mustRule(t, `{"conditions":[
		{"field":"city","op":"in","value":["Ankara","İzmir"]},
		{"field":"total_orders","op":"gte","value":3}]}`))
	if err != nil {
		t.Fatal(err)
	}
	where, args := r.where(0)
	if strings.Contains(where, "Ankara") || strings.Contains(where, "3") {
		t.Fatalf("values must be bind parameters, got SQL: %s", where)
	}
	if len(args) != 2 {
		t.Fatalf("expected 2 args, got %v", args)
	}
}

func TestAudienceCountMatchesHandWrittenSQL(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	r, err := validateRule(mustRule(t, `{"conditions":[
		{"field":"city","op":"eq","value":"İstanbul"},
		{"field":"last_cart_add","op":"within_days","value":30},
		{"field":"last_purchase","op":"not_within_days","value":30}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := countAudience(ctx, db, r)
	if err != nil {
		t.Fatal(err)
	}
	var want Audience
	err = db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE sms_opt_in), count(*) FILTER (WHERE email_opt_in)
		FROM users WHERE city = 'İstanbul'
		AND last_cart_add_at >= now() - interval '30 days'
		AND (last_purchase_at IS NULL OR last_purchase_at < now() - interval '30 days')`).
		Scan(&want.Total, &want.SMS, &want.Email)
	if err != nil {
		t.Fatal(err)
	}
	if got != want || want.Total == 0 {
		t.Fatalf("got %+v, want %+v (want must be non-empty)", got, want)
	}
}

func TestMockCityMatchIgnoresOtherWords(t *testing.T) {
	if len(provinces) != 81 {
		t.Fatalf("expected 81 provinces, got %d", len(provinces))
	}
	for _, w := range []string{"musteri", "musterilerine", "karsi", "konyaalti", "ordular", "bolum", "vanilya", "batmana kadar"} {
		for p, re := range provincePatterns {
			if re.MatchString(" " + w + " ") {
				t.Errorf("%q matched province %s", w, p)
			}
		}
	}
	for _, w := range []string{"ankara", "ankarali", "ankaradaki", "ankaralilara", "ankaradan", "ankaraya", "ankaranin"} {
		if !cityPatterns["Ankara"].MatchString(" " + w + " ") {
			t.Errorf("%q should match Ankara", w)
		}
	}
}
