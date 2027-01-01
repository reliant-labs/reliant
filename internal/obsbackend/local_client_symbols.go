package obsbackend

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/symbolicate"
)

// ClientSymbols is where the local backend finds a mobile app's debug files
// (internal/clientsymbols: .forge/client-symbols/<env>/).
type ClientSymbols interface {
	// Apps are the apps with at least one build's files filed.
	Apps() []string
	// Open reads one build's files; ok is false when none are filed.
	Open(app, build string) (*symbolicate.Build, bool, error)
}

// clientStack is one distinct stack of an app's issue records, read through
// its build's debug files.
type clientStack struct {
	service, build string
	// fingerprint is the server fingerprint the stack groups under unless
	// it is re-keyed; key the csfp1 it is re-keyed to, "" when it is not.
	fingerprint, key string
	result           symbolicate.Result
	lastSeen         time.Time
	events           int64
}

// clientStacks are the symbolicated stacks of a read, and the rekey they
// make.
type clientStacks struct {
	rekey obsquery.ClientRekey
	// newest is, for each issue fingerprint (csfp1 or server), its newest
	// stack among those read.
	newest map[string]clientStack
}

func (cs clientStacks) id(fp string) string {
	if cs.rekey.Symbolicated(fp) {
		return obsquery.LocalSymbolicatedIssueID(fp)
	}
	return obsquery.LocalIssueID(fp)
}

// symbolicatedApps are the services in n's scope, less exclude, with debug
// files filed.
func (l Local) symbolicatedApps(n Narrow, exclude []string) []string {
	if l.Symbols == nil {
		return nil
	}
	var out []string
	for _, app := range l.Symbols.Apps() {
		if len(n.Services) > 0 && !slices.Contains(n.Services, app) {
			continue
		}
		if slices.Contains(exclude, app) {
			continue
		}
		out = append(out, app)
	}
	return out
}

// clientStacks reads the distinct stacks of the scope's symbolicated apps'
// issue records and symbolicates each through its build's debug files. With
// no app to read it returns the zero value and no statement.
func (l Local) clientStacks(ctx context.Context, n Narrow, exclude []string) (clientStacks, []Statement, error) {
	cs := clientStacks{newest: map[string]clientStack{}}
	apps := l.symbolicatedApps(n, exclude)
	if len(apps) == 0 {
		return cs, nil, nil
	}
	st, err := obsquery.ClientIssueStacks{Scope: l.scope(n), Services: apps, Limit: obsquery.MaxClientStacks}.Compile()
	if err != nil {
		return cs, nil, compileErr(err)
	}
	stmts := []Statement{stmt("client app stacks", st)}
	if n.Explain {
		return cs, stmts, nil
	}
	r, err := l.run(ctx, st, DefaultLimits())
	if err != nil {
		return cs, stmts, err
	}
	builds := map[[2]string]*symbolicate.Build{}
	defer func() {
		for _, b := range builds {
			if b != nil {
				_ = b.Close()
			}
		}
	}()
	for i, row := range r.Rows {
		if i == obsquery.MaxClientStacks {
			break
		}
		if len(row) < len(obsquery.ClientIssueStackColumns) {
			return cs, stmts, Undetermined("the local ClickStack returned %d columns for client app stacks, want %d", len(row), len(obsquery.ClientIssueStackColumns))
		}
		s := clientStack{
			service: AsString(row[0]), build: AsString(row[1]), fingerprint: AsString(row[5]),
			events: AsInt(row[6]), lastSeen: AsTime(row[7]),
		}
		hash, text, typ := AsString(row[2]), AsString(row[3]), AsString(row[4])
		bk := [2]string{s.service, s.build}
		b, seen := builds[bk]
		if !seen {
			opened, ok, err := l.Symbols.Open(s.service, s.build)
			if err != nil {
				return cs, stmts, Undetermined("reading the debug files of %s build %s", s.service, s.build).Cause(err)
			}
			if ok {
				b = opened
			}
			builds[bk] = b
		}
		parsed, ok := symbolicate.ParseStack(text)
		if !ok {
			continue
		}
		if b == nil {
			// No debug files for this build: the frames as reported, and
			// what to upload.
			s.result = symbolicate.Result{Stack: parsed, Type: typ, Missing: []string{fmt.Sprintf("debug files of %s build %s", s.service, s.build)}}
		} else {
			s.result = b.Symbolicate(parsed, typ)
		}
		if fp, ok := symbolicate.Fingerprint(s.service, s.result.Type, s.result.Stack.Frames); ok && b != nil {
			s.key = fp
			if cs.rekey == nil {
				cs.rekey = obsquery.ClientRekey{}
			}
			cs.rekey[obsquery.ClientStackKey(s.service, s.build, hash)] = fp
		}
		issue := s.fingerprint
		if s.key != "" {
			issue = s.key
		}
		if prev, ok := cs.newest[issue]; !ok || s.lastSeen.After(prev.lastSeen) {
			cs.newest[issue] = s
		}
	}
	return cs, stmts, nil
}

// applySymbolication gives an issue of a symbolicated stack its csfp1 id, its
// symbolicated culprit and its deobfuscated exception type.
func (cs clientStacks) applySymbolication(i *Issue) {
	i.ID = cs.id(i.Fingerprint)
	s, ok := cs.newest[i.Fingerprint]
	if !ok || s.key == "" {
		return
	}
	if f, ok := symbolicate.Culprit(s.result.Stack.Frames); ok {
		i.Culprit = frameCulprit(f)
	}
	if t := s.result.Type; t != "" && t != i.ExceptionType {
		if i.ExceptionType != "" {
			i.Title = strings.Replace(i.Title, i.ExceptionType, t, 1)
		}
		i.ExceptionType = t
	}
}

// frameCulprit is a frame as an issue's culprit: "Cart.swift in
// Cart.checkout(discount:)", the browser issues' spelling.
func frameCulprit(f symbolicate.Frame) string {
	if f.File == "" {
		return f.Function
	}
	return path.Base(f.File) + " in " + f.Function
}

// frames are an issue's frames from its newest stack, and how they were read.
func (cs clientStacks) frames(fp string) ([]IssueFrame, *IssueSymbolication) {
	s, ok := cs.newest[fp]
	if !ok {
		return nil, nil
	}
	out := make([]IssueFrame, 0, len(s.result.Stack.Frames))
	for _, f := range s.result.Stack.Frames {
		out = append(out, IssueFrame{
			Function: f.Function, File: f.File, Line: f.Line, InApp: f.InApp,
			Module: f.Module, Symbolicated: f.Symbolicated, Inlined: f.Inlined,
		})
	}
	return out, &IssueSymbolication{Build: s.build, Symbolicated: s.key != "", Missing: s.result.Missing}
}
