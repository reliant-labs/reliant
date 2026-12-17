package adspec

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// maxAmount bounds every amount read: anything larger is refused as absurd.
const maxAmount = int64(1e15)

// MinorExponent is the number of minor-unit digits of an ISO 4217 currency.
func MinorExponent(currency string) int {
	switch strings.ToUpper(currency) {
	case "BIF", "CLP", "DJF", "GNF", "ISK", "JPY", "KMF", "KRW", "PYG", "RWF",
		"UGX", "VND", "VUV", "XAF", "XOF", "XPF":
		return 0
	case "BHD", "IQD", "JOD", "KWD", "LYD", "OMR", "TND":
		return 3
	}
	return 2
}

func pow10(n int) int64 {
	r := int64(1)
	for range n {
		r *= 10
	}
	return r
}

// microsToMinor converts micros (1e6 per major unit) to minor units,
// rounding up (a cap check) or to nearest (a report).
func microsToMinor(micros int64, exp int, up bool) int64 {
	div := pow10(6 - exp)
	q, r := micros/div, micros%div
	if up && r > 0 {
		q++
	} else if !up && r*2 >= div {
		q++
	}
	return q
}

var decimalRe = regexp.MustCompile(`^([0-9]+)(?:\.([0-9]+))?$`)

// decimalToMinor converts an exact decimal string of major units to minor
// units, rounding up or to nearest. No floats are involved.
func decimalToMinor(s string, exp int, up bool) (int64, error) {
	m := decimalRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0, fmt.Errorf("%q is not a non-negative decimal amount", s)
	}
	whole, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || whole > maxAmount {
		return 0, fmt.Errorf("%q is too large", s)
	}
	frac := m[2]
	for len(frac) < exp {
		frac += "0"
	}
	minor := whole * pow10(exp)
	if exp > 0 {
		f, _ := strconv.ParseInt(frac[:exp], 10, 64)
		minor += f
	}
	rest := frac[exp:]
	if up && strings.Trim(rest, "0") != "" {
		minor++
	} else if !up && rest != "" && rest[0] >= '5' {
		minor++
	}
	return minor, nil
}

// numString renders a JSON-ish scalar (json.Number, float64, int, string)
// as its decimal text.
func numString(v any) (string, bool) {
	switch x := v.(type) {
	case json.Number:
		return x.String(), true
	case string:
		return strings.TrimSpace(x), true
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return "", false
		}
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), true
	case int:
		return strconv.Itoa(x), true
	case int64:
		return strconv.FormatInt(x, 10), true
	case int32:
		return strconv.FormatInt(int64(x), 10), true
	}
	return "", false
}

var digitsRe = regexp.MustCompile(`^[0-9]+$`)

// strictInt reads a whole, non-negative, non-absurd integer: a JSON number
// with no fraction or a string of digits. Anything else is an error.
func strictInt(v any) (int64, error) {
	if _, isBool := v.(bool); isBool {
		return 0, fmt.Errorf("%v is not a number", v)
	}
	s, ok := numString(v)
	if !ok {
		return 0, fmt.Errorf("%v is not a number", v)
	}
	if f, isFloat := v.(float64); isFloat && f != math.Trunc(f) {
		return 0, fmt.Errorf("%v is not a whole number", v)
	}
	if !digitsRe.MatchString(s) {
		return 0, fmt.Errorf("%q is not a whole non-negative number", s)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n > maxAmount {
		return 0, fmt.Errorf("%s is out of range", s)
	}
	return n, nil
}

// reportInt reads a count from a report, tolerating "12", 12, 12.0.
func reportInt(v any) (int64, error) {
	if v == nil {
		return 0, nil
	}
	s, ok := numString(v)
	if !ok {
		return 0, fmt.Errorf("%v is not a number", v)
	}
	n, err := decimalToMinor(s, 0, false)
	if err != nil {
		return 0, err
	}
	return n, nil
}

func reportFloat(v any) (float64, error) {
	if v == nil {
		return 0, nil
	}
	s, ok := numString(v)
	if !ok {
		return 0, fmt.Errorf("%v is not a number", v)
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return f, nil
}
