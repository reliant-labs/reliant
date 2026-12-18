package sitecrawl

import "context"

// Fetcher fetches a URL with method (GET or HEAD), reading at most maxBody
// bytes of the body. It never follows a redirect. Two implementations ship:
// HandlerFetcher serves a build directory in-process, HTTPFetcher fetches
// over the network.
type Fetcher interface {
	Fetch(ctx context.Context, method, rawURL string, maxBody int64) Response
}
