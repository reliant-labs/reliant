// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm/deck"
)

// RenderDeckInput is the input to Service.RenderDeck.
type RenderDeckInput struct {
	// Title is the deck's title (the item's), for the page's title.
	Title string
	// BodyMD is the deck's markdown (the DECK format, internal/gtm/deck).
	BodyMD string
	// OmitNotes leaves the speaker notes out of the page.
	OmitNotes bool
}

// RenderedDeck is a deck rendered as one HTML document.
type RenderedDeck struct {
	// HTML is the whole page, with its own Content-Security-Policy: show it
	// in a sandboxed frame (scripts allowed, never same-origin).
	HTML string
	// Slides is how many slides it has.
	Slides int
	// RenderVersion names the renderer's output format.
	RenderVersion string
}

// RenderDeck renders a DECK body for an admitted member: a pure function of
// the text, so it reads and writes no row.
func (s *service) RenderDeck(ctx context.Context, actor Actor, in RenderDeckInput) (RenderedDeck, error) {
	if err := s.admit(ctx, actor); err != nil {
		return RenderedDeck{}, err
	}
	if err := checkLen("title", in.Title, 0, MaxTitleLen); err != nil {
		return RenderedDeck{}, err
	}
	if err := checkLen("body_md", in.BodyMD, 0, MaxBodyLen); err != nil {
		return RenderedDeck{}, err
	}
	page, err := deck.Render(in.Title, in.BodyMD, deck.Options{OmitNotes: in.OmitNotes})
	if errors.Is(err, deck.ErrNotRenderable) {
		return RenderedDeck{}, invalid("body_md", strings.TrimPrefix(err.Error(), deck.ErrNotRenderable.Error()+": "))
	}
	if err != nil {
		return RenderedDeck{}, err
	}
	return RenderedDeck{HTML: page.HTML, Slides: page.Slides, RenderVersion: deck.RenderVersion}, nil
}
