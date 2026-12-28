package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A segment rule is a list of conditions joined with AND. The LLM produces it
// as JSON; validateRule checks it against a fixed whitelist and where() turns
// it into SQL with bind parameters. LLM text never becomes SQL directly:
// column names come from the `columns` map below, values are $n parameters.

type Condition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

type Rule struct {
	Conditions []Condition `json:"conditions"`
}

type Audience struct {
	Total int `json:"total"`
	SMS   int `json:"sms"`   // matching users with SMS consent
	Email int `json:"email"` // matching users with email consent
}

// Allowed fields, their database column and the operators they support.
var columns = map[string]string{
	"city":          "city",
	"last_cart_add": "last_cart_add_at",
	"last_purchase": "last_purchase_at",
	"total_orders":  "total_orders",
	"total_spent":   "total_spent",
}

var allowedOps = map[string][]string{
	"city":          {"eq", "in"},
	"last_cart_add": {"within_days", "not_within_days"},
	"last_purchase": {"within_days", "not_within_days"},
	"total_orders":  {"eq", "gte", "lte"},
	"total_spent":   {"gte", "lte"},
}

const maxConditions = 8

// validateRule returns a normalised copy of the rule (canonical city names,
// integer days) or an error that explains what is wrong.
func validateRule(r Rule) (Rule, error) {
	if len(r.Conditions) == 0 {
		return Rule{}, errors.New("kural en az bir koşul içermeli; tüm kullanıcılara gönderim desteklenmiyor")
	}
	if len(r.Conditions) > maxConditions {
		return Rule{}, fmt.Errorf("en fazla %d koşul olabilir", maxConditions)
	}
	out := Rule{}
	seen := map[string]bool{}
	for i, c := range r.Conditions {
		ops, ok := allowedOps[c.Field]
		if !ok {
			return Rule{}, fmt.Errorf("koşul %d: desteklenmeyen alan %q", i+1, c.Field)
		}
		if !contains(ops, c.Op) {
			return Rule{}, fmt.Errorf("koşul %d: %q alanı için desteklenmeyen operatör %q", i+1, c.Field, c.Op)
		}
		if seen[c.Field+"/"+c.Op] {
			return Rule{}, fmt.Errorf("koşul %d: %s %s birden fazla kez kullanılmış", i+1, c.Field, c.Op)
		}
		seen[c.Field+"/"+c.Op] = true

		value, err := validateValue(c)
		if err != nil {
			return Rule{}, fmt.Errorf("koşul %d (%s): %w", i+1, c.Field, err)
		}
		out.Conditions = append(out.Conditions, Condition{Field: c.Field, Op: c.Op, Value: value})
	}
	return out, nil
}

func validateValue(c Condition) (any, error) {
	switch {
	case c.Field == "city" && c.Op == "eq":
		return canonicalCity(c.Value)
	case c.Field == "city" && c.Op == "in":
		list, ok := c.Value.([]any)
		if !ok || len(list) == 0 || len(list) > len(cities) {
			return nil, errors.New("şehir listesi bekleniyordu")
		}
		var names []string
		for _, v := range list {
			name, err := canonicalCity(v)
			if err != nil {
				return nil, err
			}
			names = append(names, name)
		}
		return names, nil
	case c.Field == "last_cart_add" || c.Field == "last_purchase":
		return wholeNumber(c.Value, 1, 365)
	case c.Field == "total_orders":
		return wholeNumber(c.Value, 0, 10000)
	case c.Field == "total_spent":
		f, ok := c.Value.(float64)
		if !ok || f < 0 || f > 10_000_000 {
			return nil, errors.New("0 ile 10.000.000 arasında bir tutar bekleniyordu")
		}
		return f, nil
	}
	return nil, errors.New("beklenmeyen koşul")
}

// canonicalCity maps "istanbul", "Istanbul" or "İstanbul" to "İstanbul" and
// rejects cities that do not exist in the data.
func canonicalCity(v any) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errors.New("şehir adı metin olmalı")
	}
	for _, c := range cities {
		if asciiLower(strings.TrimSpace(s)) == asciiLower(c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("bilinmeyen şehir %q (desteklenenler: %s)", s, strings.Join(cities, ", "))
}

// JSON numbers arrive as float64; accept only whole numbers in range.
func wholeNumber(v any, min, max int) (int, error) {
	f, ok := v.(float64)
	if !ok || f != math.Trunc(f) || f < float64(min) || f > float64(max) {
		return 0, fmt.Errorf("%d ile %d arasında tam sayı bekleniyordu", min, max)
	}
	return int(f), nil
}

// where builds "cond AND cond ..." for a validated rule. Placeholders start at
// $(argOffset+1) so callers can put their own parameters first.
func (r Rule) where(argOffset int) (string, []any) {
	var parts []string
	var args []any
	param := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", argOffset+len(args))
	}
	for _, c := range r.Conditions {
		col := columns[c.Field] // whitelisted, never LLM text
		switch c.Op {
		case "eq":
			parts = append(parts, col+" = "+param(c.Value))
		case "in":
			parts = append(parts, col+" = ANY("+param(c.Value)+")")
		case "gte":
			parts = append(parts, col+" >= "+param(c.Value))
		case "lte":
			parts = append(parts, col+" <= "+param(c.Value))
		case "within_days":
			parts = append(parts, col+" >= now() - make_interval(days => "+param(c.Value)+")")
		case "not_within_days":
			p := param(c.Value)
			parts = append(parts, "("+col+" IS NULL OR "+col+" < now() - make_interval(days => "+p+"))")
		}
	}
	return strings.Join(parts, " AND "), args
}

// querier is satisfied by both the connection pool and a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func countAudience(ctx context.Context, db querier, r Rule) (Audience, error) {
	where, args := r.where(0)
	var a Audience
	err := db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE sms_opt_in), count(*) FILTER (WHERE email_opt_in)
		FROM users WHERE `+where, args...).Scan(&a.Total, &a.SMS, &a.Email)
	return a, err
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
