// Copyright (c) 2026 Reliant Labs
package drivererrors

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// statusError is a provider error with the HTTP status it was answered with.
// Its text is the provider's, unchanged.
type statusError struct {
	err    error
	status int
}

func (e *statusError) Error() string { return e.err.Error() }
func (e *statusError) Unwrap() error { return e.err }

// WithStatus returns err carrying the HTTP status the provider answered with,
// for StatusOf. The drivers set it (drivers.markProviderError), since the
// workflow runtime may not import the SDKs' error types. err is returned
// unchanged when the status is not known (0) or err carries one already.
func WithStatus(err error, status int) error {
	var known *statusError
	if err == nil || status == 0 || errors.As(err, &known) {
		return err
	}
	return &statusError{err: err, status: status}
}

// StatusOf returns the HTTP status of a failed provider request, or 0 when
// err states none: the one a driver recorded (WithStatus), else the one
// printed in the text. An error the provider sent inside a stream has none of
// its own, since the stream was answered with 200; the code in its body is
// used then.
func StatusOf(err error) int {
	if err == nil {
		return 0
	}
	text := err.Error()
	var status int
	var known *statusError
	if errors.As(err, &known) {
		status = known.status
	} else {
		status = StatusFromText(text)
	}
	if status < http.StatusBadRequest {
		if m := inBandCode.FindStringSubmatch(text); m != nil {
			return leadingStatus(m[1])
		}
	}
	return status
}

// inBandCode is the status in the body of an error sent mid-stream:
// OpenRouter's {"code":429,...}, LiteLLM's {"code":"429",...}. StatusFromText
// does not read it: an overflow sent mid-stream is an overflow whatever its
// code says (IsOverflowFailure).
var inBandCode = regexp.MustCompile(`"code":\s*"?([45]\d{2})"?\s*[,}]`)

// statusPatterns find the HTTP status a driver printed into an error's text:
// the SDKs' request line `POST "url": 400 Bad Request` (nothing but the body
// follows a status Go has no name for, such as 529), the hand-rolled drivers'
// "status 400" / "(status 400)", genai's "Error 400, Message: ...", and a
// status followed by its name. Each needs the words around the number: a
// port, a request id or a token count can hold the same digits.
var statusPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\b[A-Z]+ "[^"\s]+": (\d{3})\b`),
	regexp.MustCompile(`(?i)\bstatus(?: code)?:? (\d{3})\b`),
	regexp.MustCompile(`\bError (\d{3}), Message:`),
	regexp.MustCompile(`\bHTTP (\d{3})\b`),
	namedStatus(),
}

// namedStatus matches a failure status followed by its own name, "429 Too
// Many Requests".
func namedStatus() *regexp.Regexp {
	var named []string
	for status := http.StatusBadRequest; status < 600; status++ {
		if name := http.StatusText(status); name != "" {
			named = append(named, strconv.Itoa(status)+" "+regexp.QuoteMeta(name))
		}
	}
	return regexp.MustCompile(`(?i)\b(` + strings.Join(named, "|") + `)\b`)
}

// StatusFromText returns the HTTP status printed in an error's text, or 0.
// The first one wins: what follows it is the provider's body, which can quote
// another.
func StatusFromText(text string) int {
	status, at := 0, len(text)
	for _, re := range statusPatterns {
		if m := re.FindStringSubmatchIndex(text); m != nil && m[2] < at {
			status, at = leadingStatus(text[m[2]:]), m[2]
		}
	}
	return status
}

// leadingStatus reads the three digits a pattern matched.
func leadingStatus(text string) int {
	status, _ := strconv.Atoi(text[:3])
	return status
}
