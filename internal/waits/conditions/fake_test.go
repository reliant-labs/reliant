// Copyright (c) 2026 Reliant Labs

package conditions_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// fakeReader is GitHub as a map: one repository (id 42, "o/r") whose pull
// requests, reviews, suites, refs and comparisons the test sets. Each read
// answers 304 when it is sent the ETag of what it would answer; calls are
// counted by method.
type fakeReader struct {
	pulls    map[int]conditions.Pull
	reviews  map[int][]conditions.Review
	suites   map[string][]conditions.CheckSuite
	refs     []conditions.Ref
	compare  map[string]conditions.CompareStatus // "base...head"
	errs     map[string]error                    // by method
	calls    map[string]int
	etagSeen map[string]string // method → the etag last sent
}

func newFake() *fakeReader {
	return &fakeReader{
		pulls:    map[int]conditions.Pull{},
		reviews:  map[int][]conditions.Review{},
		suites:   map[string][]conditions.CheckSuite{},
		compare:  map[string]conditions.CompareStatus{},
		errs:     map[string]error{},
		calls:    map[string]int{},
		etagSeen: map[string]string{},
	}
}

func (f *fakeReader) call(method, etag string) error {
	f.calls[method]++
	f.etagSeen[method] = etag
	return f.errs[method]
}

// tag is a value's ETag: its printed form.
func tag(v any) string { return fmt.Sprintf("%q", fmt.Sprint(v)) }

func (f *fakeReader) GetRepo(_ context.Context, _ string, fullName string) (conditions.Repo, error) {
	if err := f.call("GetRepo", ""); err != nil {
		return conditions.Repo{}, err
	}
	if !strings.EqualFold(fullName, "o/r") {
		return conditions.Repo{}, conditions.ErrNoAccess
	}
	return conditions.Repo{ID: 42, FullName: "o/r"}, nil
}

func (f *fakeReader) GetPull(_ context.Context, _ string, repoID int64, n int, etag string) (conditions.Pull, conditions.Meta, error) {
	if err := f.call("GetPull", etag); err != nil {
		return conditions.Pull{}, conditions.Meta{}, err
	}
	p, ok := f.pulls[n]
	if repoID != 42 || !ok {
		return conditions.Pull{}, conditions.Meta{}, conditions.ErrNoAccess
	}
	if t := tag(p); etag == t {
		return conditions.Pull{}, conditions.Meta{ETag: etag, NotModified: true}, nil
	}
	return p, conditions.Meta{ETag: tag(p)}, nil
}

func (f *fakeReader) ListReviews(_ context.Context, _ string, _ int64, n int, etag string) ([]conditions.Review, conditions.Meta, error) {
	if err := f.call("ListReviews", etag); err != nil {
		return nil, conditions.Meta{}, err
	}
	rs := f.reviews[n]
	if t := tag(rs); etag == t {
		return nil, conditions.Meta{ETag: etag, NotModified: true}, nil
	}
	return rs, conditions.Meta{ETag: tag(rs)}, nil
}

func (f *fakeReader) ListCheckSuites(_ context.Context, _ string, _ int64, sha, etag string) ([]conditions.CheckSuite, conditions.Meta, error) {
	if err := f.call("ListCheckSuites", etag); err != nil {
		return nil, conditions.Meta{}, err
	}
	ss := f.suites[sha]
	if t := tag(ss); etag == t {
		return nil, conditions.Meta{ETag: etag, NotModified: true}, nil
	}
	return ss, conditions.Meta{ETag: tag(ss)}, nil
}

func (f *fakeReader) MatchingRefs(_ context.Context, _ string, _ int64, prefix, etag string) ([]conditions.Ref, conditions.Meta, error) {
	if err := f.call("MatchingRefs", etag); err != nil {
		return nil, conditions.Meta{}, err
	}
	var out []conditions.Ref
	for _, r := range f.refs {
		if strings.HasPrefix(r.Ref, "refs/"+prefix) {
			out = append(out, r)
		}
	}
	if t := tag(out); etag == t {
		return nil, conditions.Meta{ETag: etag, NotModified: true}, nil
	}
	return out, conditions.Meta{ETag: tag(out)}, nil
}

func (f *fakeReader) Compare(_ context.Context, _ string, _ int64, base, head string) (conditions.CompareStatus, error) {
	if err := f.call("Compare", ""); err != nil {
		return "", err
	}
	if s, ok := f.compare[base+"..."+head]; ok {
		return s, nil
	}
	return conditions.CompareBehind, nil
}

var _ conditions.GitHubReader = (*fakeReader)(nil)
