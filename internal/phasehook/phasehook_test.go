package phasehook

import (
	"context"
	"errors"
	"testing"
)

// With no Starter in the context a span is a no-op, and the context is
// handed back as it was.
func TestStartWithoutAStarterDoesNothing(t *testing.T) {
	ctx := context.Background()
	got, s := Start(ctx, "download")
	if got != ctx || s == nil {
		t.Fatalf("Start = %v, %v", got, s)
	}
	s.Add(BytesDownloaded, 1)
	s.Target("kcl")
	s.End(errors.New("ignored"))
}

func TestStartRecordsThroughTheStarter(t *testing.T) {
	var rec Recorder
	ctx := With(context.Background(), rec.Start)
	_, s := Start(ctx, "download")
	s.Target("kcl")
	s.Add(BytesDownloaded, 3)
	s.Add(BytesDownloaded, 4)
	s.End(nil)
	failed := errors.New("boom")
	if err := Run(ctx, "upload", func(context.Context) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("Run = %v", err)
	}
	spans := rec.Spans()
	if len(spans) != 2 {
		t.Fatalf("spans = %+v", spans)
	}
	if d := spans[0]; d.Name != "download" || d.TargetOf != "kcl" || d.Counters[BytesDownloaded] != 7 || !d.Ended || d.Err != nil {
		t.Errorf("download = %+v", d)
	}
	if u := spans[1]; u.Name != "upload" || !u.Ended || !errors.Is(u.Err, failed) {
		t.Errorf("upload = %+v", u)
	}
}
