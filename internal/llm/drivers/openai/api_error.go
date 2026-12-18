// Copyright (c) 2025 Reliant Labs
package openai

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v3"
)

// WithAPIErrorDetail returns err with the provider's error body restored to
// its text, for every driver that calls a provider through openai-go.
//
// Since v3.71 openai-go renders an *openai.Error as the bare status ("OpenAI
// API error: 400 Bad Request") and drops the request line and the body it
// printed before. The provider's own words are what the rest of the system
// reads: context-overflow and credential classification, the status parsed back
// from text after Temporal stringifies an activity error
// (drivererrors.StatusFromText), and the message the user is shown ("prompt is
// too long", "model is not supported"). So the SDK's error is wrapped, at the
// point a driver receives it, in one whose text is the one openai-go printed
// before:
//
//	POST "https://api.openai.com/v1/responses": 400 Bad Request {"message":"…",…}
//
// The URL is printed redacted (no userinfo password). The *openai.Error stays
// in the chain for errors.As. err is returned unchanged when it holds no
// *openai.Error or already carries the detail.
func WithAPIErrorDetail(err error) error {
	var apiErr *openai.Error
	if err == nil || !errors.As(err, &apiErr) || apiErr == nil {
		return err
	}
	var detailed *apiErrorDetail
	if errors.As(err, &detailed) {
		return err
	}
	// err may wrap the SDK's error; its text then embeds the SDK's summary,
	// which is what is replaced.
	text := strings.Replace(err.Error(), apiErr.Error(), apiErrorText(apiErr), 1)
	return &apiErrorDetail{err: err, text: text}
}

// apiErrorDetail is an openai-go error with the text WithAPIErrorDetail gives it.
type apiErrorDetail struct {
	err  error
	text string
}

func (e *apiErrorDetail) Error() string { return e.text }
func (e *apiErrorDetail) Unwrap() error { return e.err }

// apiErrorText is the text openai-go gave an *openai.Error before v3.71: the
// request line, the status, and the decoded `error` object of the body.
func apiErrorText(e *openai.Error) string {
	status := e.StatusCode
	if e.Response != nil {
		status = e.Response.StatusCode
	}
	if e.Request == nil || e.Request.URL == nil {
		return strings.TrimSpace(fmt.Sprintf("%d %s %s", status, http.StatusText(status), e.RawJSON()))
	}
	return fmt.Sprintf("%s %q: %d %s %s", e.Request.Method, e.Request.URL.Redacted(), status, http.StatusText(status), e.RawJSON())
}
