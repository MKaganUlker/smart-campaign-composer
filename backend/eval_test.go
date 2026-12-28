package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestEval runs evals/cases.json through the real pipeline (prompt, JSON
// parsing, validation, repair round). By default it uses the mock LLM, which
// mostly shows that the mock and the validator agree with the expected
// answers. To evaluate real Claude:
//
//	EVAL_LLM=claude ANTHROPIC_API_KEY=... go test -run TestEval -v
//
// (or `make eval-claude`). That path makes real, billed API calls.
func TestEval(t *testing.T) {
	var llm LLM = mockLLM{}
	name := "mock"
	if os.Getenv("EVAL_LLM") == "claude" {
		key := os.Getenv("ANTHROPIC_API_KEY")
		if key == "" {
			t.Fatal("EVAL_LLM=claude needs ANTHROPIC_API_KEY")
		}
		model := env("ANTHROPIC_MODEL", "claude-opus-5-6")
		llm, name = newClaudeLLM(key, model), "claude:"+model
	}

	raw, err := os.ReadFile("evals/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Brief       string      `json:"brief"`
		Conditions  []Condition `json:"conditions"`
		ExpectError string      `json:"expect_error"`   // why an error is expected
		ErrContains string      `json:"error_contains"` // text the user-facing message must contain
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}

	passed := 0
	for i, c := range cases {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		rule, _, err := generateSegment(ctx, llm, c.Brief)
		problem := ""
		switch {
		case c.ExpectError != "" && err == nil:
			problem = fmt.Sprintf("expected an error (%s), got rule %v", c.ExpectError, ruleKey(rule))
		case c.ExpectError != "" && !isBriefError(err):
			problem = fmt.Sprintf("expected a BriefError, got %v", err)
		case c.ErrContains != "" && !strings.Contains(err.Error(), c.ErrContains):
			problem = fmt.Sprintf("error message should mention %q, got %q", c.ErrContains, err.Error())
		case c.ExpectError == "" && err != nil:
			problem = "unexpected error: " + err.Error()
		case c.ExpectError == "":
			want, _ := validateRule(Rule{Conditions: c.Conditions})
			if ruleKey(rule) != ruleKey(want) {
				problem = fmt.Sprintf("rule mismatch\n  got  %s\n  want %s", ruleKey(rule), ruleKey(want))
			} else if content, issues, err := generateContent(ctx, llm, c.Brief,
				map[string]int{"first_name": 20, "last_name": 15, "city": 9}, func(string, string) {}); err != nil || len(issues) > 0 {
				problem = fmt.Sprintf("content: err=%v issues=%v content=%+v", err, issues, content)
			}
		}
		cancel()
		if problem == "" {
			passed++
		} else {
			t.Errorf("case %d %.60q: %s", i+1, c.Brief, problem)
		}
	}
	t.Logf("eval with %s: %d/%d cases passed", name, passed, len(cases))
}

// ruleKey is an order-independent string form of a rule.
func ruleKey(r Rule) string {
	var parts []string
	for _, c := range r.Conditions {
		v := c.Value
		if list, ok := v.([]string); ok {
			list = append([]string(nil), list...)
			sort.Strings(list)
			v = list
		}
		b, _ := json.Marshal(v)
		parts = append(parts, c.Field+" "+c.Op+" "+string(b))
	}
	sort.Strings(parts)
	return strings.Join(parts, " AND ")
}
