package engine_run

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	enginev1connect "github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
)

// EventsSSEPattern is StreamRunEvents' REST route: the run's events as
// server-sent events (text/event-stream).
const EventsSSEPattern = "GET /engine/v1/runs/{run_id}/events"

// The Connect streaming protocol's envelope (connectrpc.com/docs/protocol):
// a flags byte, a big-endian uint32 length, then the message.
const (
	envelopeHeader   = 5
	flagEndStream    = 0x02
	maxEnvelopeBytes = 16 << 20
)

// eventsSSE serves EventsSSEPattern by relaying the request, in process, to
// the StreamRunEvents Connect procedure on the same mux, with the caller's
// headers: the relayed call is authenticated, scope-checked, allowlisted and
// admitted by exactly the chain any Connect call is, and this handler only
// translates its frames into SSE. vanguard cannot serve this stream as REST:
// it maps only a google.api.HttpBody stream, and a REST shape must not change
// the typed Connect stream.
type eventsSSE struct{ mux http.Handler }

func newEventsSSE(mux http.Handler) *eventsSSE { return &eventsSSE{mux: mux} }

func (h *eventsSSE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	after, err := afterSeqOf(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_argument", err.Error())
		return
	}
	body, err := protojson.Marshal(&pb.StreamRunEventsRequest{RunId: r.PathValue("run_id"), AfterSeq: after})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "could not encode the stream request")
		return
	}
	env := make([]byte, envelopeHeader, envelopeHeader+len(body))
	binary.BigEndian.PutUint32(env[1:], uint32(len(body)))
	env = append(env, body...)

	inner, err := http.NewRequestWithContext(r.Context(), http.MethodPost, enginev1connect.EngineRunServiceStreamRunEventsProcedure, bytes.NewReader(env))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal", "could not relay the stream request")
		return
	}
	for k, vs := range r.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Content-Type", "Content-Length", "Accept-Encoding", "Connect-Accept-Encoding", "Connect-Content-Encoding",
			"Connect-Protocol-Version", "Connect-Timeout-Ms", "Last-Event-Id":
			continue
		}
		inner.Header[k] = vs
	}
	inner.Header.Set("Content-Type", "application/connect+json")
	inner.RemoteAddr, inner.Host, inner.TLS = r.RemoteAddr, r.Host, r.TLS

	pr, pw := io.Pipe()
	rw := &pipeWriter{header: http.Header{}, w: pw}
	go func() {
		h.mux.ServeHTTP(rw, inner)
		_ = pw.Close()
	}()
	// Ends the relayed call (its writes fail) if this one stops reading.
	defer pr.CloseWithError(errors.New("sse client went away"))

	in := bufio.NewReader(pr)
	started := false
	flusher, _ := w.(http.Flusher)
	for {
		flags, msg, err := readEnvelope(in)
		if err != nil {
			if !started {
				// The relayed handler answered without a stream (it refused
				// the request before Connect framed one).
				writeJSONError(w, http.StatusInternalServerError, "internal", "the event stream ended before it began")
			}
			return
		}
		if flags&flagEndStream != 0 {
			endStream(w, msg, started)
			return
		}
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
			started = true
		}
		var resp pb.StreamRunEventsResponse
		if err := protojson.Unmarshal(msg, &resp); err != nil {
			return
		}
		if _, err := io.WriteString(w, sseFrame(&resp)); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// afterSeqOf is where a reader resumes: ?after_seq, else the Last-Event-ID
// header an EventSource sends on reconnect (the id of each message is its
// seq), else 0.
func afterSeqOf(r *http.Request) (int64, error) {
	v := r.URL.Query().Get("after_seq")
	if v == "" {
		v = r.Header.Get("Last-Event-ID")
	}
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("after_seq must be a non-negative integer, got %q", v)
	}
	return n, nil
}

// sseFrame is one stream message as SSE: an event as a message whose id is
// its seq and whose event is its type, a heartbeat as a comment.
func sseFrame(resp *pb.StreamRunEventsResponse) string {
	if hb := resp.GetHeartbeat(); hb != nil {
		return ": heartbeat " + strconv.FormatInt(hb.GetLastSeq(), 10) + "\n\n"
	}
	e := resp.GetEvent()
	if e == nil {
		return ""
	}
	data, err := protojson.Marshal(e)
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "id: %d\nevent: %s\n", e.GetSeq(), e.GetType())
	// protojson writes no newline, but SSE ends a field at one: split anyway.
	for _, line := range strings.Split(string(data), "\n") {
		b.WriteString("data: ")
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString("\n")
	return b.String()
}

// connectEndStream is the Connect protocol's end-of-stream message.
type connectEndStream struct {
	Error *struct {
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Details json.RawMessage `json:"details,omitempty"`
	} `json:"error,omitempty"`
}

// endStream ends the SSE response. An error before the first message is the
// HTTP response itself (status and Connect's JSON error), so a REST caller
// reads a refusal as one; after it, an `error` event.
func endStream(w http.ResponseWriter, msg []byte, started bool) {
	var end connectEndStream
	_ = json.Unmarshal(msg, &end)
	if end.Error == nil {
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
		}
		return
	}
	if !started {
		writeJSONError(w, httpStatusOf(end.Error.Code), end.Error.Code, end.Error.Message)
		return
	}
	data, _ := json.Marshal(map[string]string{"code": end.Error.Code, "message": end.Error.Message})
	_, _ = io.WriteString(w, "event: error\ndata: "+string(data)+"\n\n")
}

func readEnvelope(r *bufio.Reader) (byte, []byte, error) {
	var head [envelopeHeader]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[1:])
	if n > maxEnvelopeBytes {
		return 0, nil, fmt.Errorf("stream message of %d bytes is too large", n)
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(r, msg); err != nil {
		return 0, nil, err
	}
	return head[0], msg, nil
}

// httpStatusOf is the HTTP status of a Connect error code
// (connectrpc.com/docs/protocol#error-codes).
func httpStatusOf(code string) int {
	switch code {
	case "canceled":
		return 499
	case "invalid_argument", "failed_precondition", "out_of_range":
		return http.StatusBadRequest
	case "unauthenticated":
		return http.StatusUnauthorized
	case "permission_denied":
		return http.StatusForbidden
	case "not_found":
		return http.StatusNotFound
	case "already_exists", "aborted":
		return http.StatusConflict
	case "resource_exhausted":
		return http.StatusTooManyRequests
	case "unimplemented":
		return http.StatusNotImplemented
	case "unavailable":
		return http.StatusServiceUnavailable
	case "deadline_exceeded":
		return http.StatusGatewayTimeout
	}
	return http.StatusInternalServerError
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}

// pipeWriter is the relayed call's ResponseWriter: its body is piped to
// eventsSSE, which reads it as it is written.
type pipeWriter struct {
	header http.Header
	w      *io.PipeWriter
	status int
}

func (p *pipeWriter) Header() http.Header         { return p.header }
func (p *pipeWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeWriter) WriteHeader(status int)      { p.status = status }

// Flush is a no-op: every Write already reaches the reader through the pipe.
func (p *pipeWriter) Flush() {}
