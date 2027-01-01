package regressiontest

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// sanitizer replaces recorded values with synthetic ones of the same shape:
//
//	recorded                         the test's
//	an ID                            "id-1", or a synthetic UUID for a UUID;
//	                                 equal IDs get equal placeholders
//	[len=42], text                   filler of that length
//	an integer in [-1000, 1000], or  itself: boundary bugs turn on such
//	within 1 of a width's limit      values, and they identify nobody
//	any other integer                one of the same sign and digit count
//	a fraction                       its whole part by the rules above, and
//	                                 .5: 37.7749 can be where someone lives
//	a bool, an enum                  itself
type sanitizer struct {
	placeholders map[string]string
	// recorded holds every recorded value, so that no synthetic one equals
	// one by accident.
	recorded map[string]bool
	n        int
}

func newSanitizer(args map[string]string) *sanitizer {
	s := &sanitizer{placeholders: map[string]string{}, recorded: map[string]bool{}}
	for _, v := range args {
		s.recorded[v] = true
	}
	return s
}

var uuidRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// id is v's placeholder. An empty ID stays empty: often enough it is the bug.
func (s *sanitizer) id(v string) string {
	if v == "" {
		return ""
	}
	form := "id-%d"
	if uuidRe.MatchString(v) {
		form = "00000000-0000-4000-8000-%012d"
	}
	for s.placeholders[v] == "" {
		s.n++
		if p := fmt.Sprintf(form, s.n); !s.recorded[p] {
			s.placeholders[v] = p
		}
	}
	return s.placeholders[v]
}

const keptMagnitude = 1000

// integer returns the test's value for a recorded integer (a decimal string),
// and whether that is the recorded one.
func (s *sanitizer) integer(v string) (string, bool) {
	neg := strings.HasPrefix(v, "-")
	u, err := strconv.ParseUint(strings.TrimPrefix(v, "-"), 10, 64)
	if err != nil {
		return "0", false
	}
	if u <= keptMagnitude || nearWidthLimit(u) {
		return v, true
	}
	return s.digits(len(strconv.FormatUint(u, 10)), neg), false
}

// digits is an integer of n digits.
func (s *sanitizer) digits(n int, neg bool) string {
	base := uint64(1)
	for range max(1, min(n, 20)) - 1 {
		base *= 10
	}
	for i := uint64(0); ; i++ {
		v := strconv.FormatUint(base+i, 10)
		if neg {
			v = "-" + v
		}
		if !s.recorded[v] {
			return v
		}
	}
}

// nearWidthLimit reports whether the magnitude u is within 1 of the largest
// or smallest value of an integer width.
func nearWidthLimit(u uint64) bool {
	for _, k := range []uint{15, 16, 31, 32, 63} {
		if limit := uint64(1) << k; u >= limit-2 && u <= limit+1 {
			return true
		}
	}
	return u >= math.MaxUint64-1
}

// float is integer for a floating-point number.
func (s *sanitizer) float(f float64) (expr string, kept bool) {
	switch {
	case math.IsNaN(f):
		return mathPkg + "NaN()", true
	case math.IsInf(f, 0):
		return fmt.Sprintf("%sInf(%d)", mathPkg, int(math.Copysign(1, f))), true
	case math.Abs(f) >= 1e15: // past the integers a float64 has a digit for
		return strconv.FormatFloat(math.Copysign(1e15, f), 'g', -1, 64), false
	}
	whole, frac := math.Modf(f)
	v, kept := s.integer(strconv.FormatFloat(math.Abs(whole), 'f', 0, 64))
	if f < 0 {
		v = "-" + v
	}
	if frac != 0 {
		return v + ".5", false
	}
	return v, kept
}
