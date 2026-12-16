package engine_usage

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/engineusage"
)

// ExportChunkSize is the most file bytes one ExportUsageResponse carries.
const ExportChunkSize = 64 << 10

// Export content types, sent on the first response.
const (
	ContentTypeCSV  = "text/csv"
	ContentTypeJSON = "application/json"
)

var exportFormats = map[pb.UsageFormat]struct {
	format      engineusage.Format
	contentType string
}{
	pb.UsageFormat_USAGE_FORMAT_CSV:  {engineusage.FormatCSV, ContentTypeCSV},
	pb.UsageFormat_USAGE_FORMAT_JSON: {engineusage.FormatJSON, ContentTypeJSON},
}

// ExportUsage streams the caller's org's whole Engine usage over the range as
// one CSV or JSON file, in chunks of at most ExportChunkSize. engineusage
// authorizes the caller and validates the query before it writes anything,
// so a refusal ends the stream with no data sent.
func (s *Service) ExportUsage(
	ctx context.Context,
	req *connect.Request[pb.ExportUsageRequest],
	stream *connect.ServerStream[pb.ExportUsageResponse],
) error {
<<<<<<< HEAD
=======
	if err := requireCaller(ctx); err != nil {
		return err
	}
>>>>>>> refs/remotes/origin/main
	dims, err := groupBy(req.Msg.GetGroupBy())
	if err != nil {
		return svcerr.Wrap(err)
	}
	f, ok := exportFormats[req.Msg.GetFormat()]
	if !ok {
		return svcerr.Wrap(svcerr.InvalidArgument("format must be CSV or JSON"))
	}
	w := &chunkWriter{send: stream.Send, contentType: f.contentType}
	err = s.deps.Usage.ExportUsage(ctx, engineusage.ExportQuery{
		GroupBy: dims,
		Start:   timeOf(req.Msg.GetStartTime()),
		End:     timeOf(req.Msg.GetEndTime()),
		Format:  f.format,
	}, w)
	if err == nil {
		err = w.flush()
	}
	if err != nil {
		return svcerr.Wrap(err)
	}
	return nil
}

// chunkWriter sends what is written to it as ExportUsageResponse chunks of
// ExportChunkSize, the first carrying contentType. A send error is returned
// from the Write that made it, which stops the export.
type chunkWriter struct {
	send        func(*pb.ExportUsageResponse) error
	contentType string
	buf         []byte
	sent        bool
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		take := min(ExportChunkSize-len(w.buf), len(p))
		w.buf = append(w.buf, p[:take]...)
		p = p[take:]
		if len(w.buf) == ExportChunkSize {
			if err := w.flush(); err != nil {
				return n - len(p), err
			}
		}
	}
	return n, nil
}

// flush sends the buffered bytes, if any; an export that wrote nothing
// still sends one response naming the content type.
func (w *chunkWriter) flush() error {
	if len(w.buf) == 0 && w.sent {
		return nil
	}
	msg := &pb.ExportUsageResponse{Data: w.buf}
	if !w.sent {
		msg.ContentType = w.contentType
	}
	if err := w.send(msg); err != nil {
		return err
	}
	w.sent = true
	w.buf = make([]byte, 0, ExportChunkSize)
	return nil
}
