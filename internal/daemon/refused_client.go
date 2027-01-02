// Copyright (c) 2026 Reliant Labs

package daemon

import "context"

// Refused is the client of a call that may not use a machine: every operation
// fails with why, and nothing is sent anywhere. A tool whose work on a machine
// is optional then answers with the reason, as it answers with any other
// failure of that part.
func Refused(why error) Client { return refusedClient{why: why} }

// RefusalOf is why c may not use a machine, nil when it is no Refused client.
// It looks through wrappers as IsRemote does.
func RefusalOf(c Client) error {
	for c != nil {
		if refused, ok := c.(refusedClient); ok {
			return refused.why
		}
		w, ok := c.(interface{ Unwrap() Client })
		if !ok {
			return nil
		}
		c = w.Unwrap()
	}
	return nil
}

type refusedClient struct{ why error }

func (c refusedClient) ReadFile(context.Context, string, *ReadFileOpts) (*FileContent, error) {
	return nil, c.why
}

func (c refusedClient) WriteFile(context.Context, string, string) (*WriteResult, error) {
	return nil, c.why
}

func (c refusedClient) WriteBinaryFile(context.Context, string, []byte) (*WriteResult, error) {
	return nil, c.why
}

func (c refusedClient) CreateBinaryFile(context.Context, string, []byte) (*WriteResult, error) {
	return nil, c.why
}

func (c refusedClient) PatchFile(context.Context, string, []PatchEdit) (*PatchResult, error) {
	return nil, c.why
}

func (c refusedClient) StatFile(context.Context, string) (*FileStat, error) { return nil, c.why }

func (c refusedClient) ListDirectory(context.Context, string) ([]DirEntry, error) {
	return nil, c.why
}

func (c refusedClient) GlobFiles(context.Context, string, *GlobOpts) (*GlobResult, error) {
	return nil, c.why
}

func (c refusedClient) SearchFiles(context.Context, string, *SearchOpts) (*SearchResult, error) {
	return nil, c.why
}

func (c refusedClient) FindReplace(context.Context, string, string, *FindReplaceOpts) (*FindReplaceResult, error) {
	return nil, c.why
}

func (c refusedClient) CreateDirectory(context.Context, string) error { return c.why }

func (c refusedClient) DeletePath(context.Context, string) error { return c.why }

func (c refusedClient) ReadBinaryFile(context.Context, string, int64) ([]byte, error) {
	return nil, c.why
}

func (c refusedClient) PDFPageCount(context.Context, string) (int, error) { return 0, c.why }

func (c refusedClient) ReadPDFPages(context.Context, string, string) ([]byte, error) {
	return nil, c.why
}

func (c refusedClient) RunCommand(context.Context, *RunCommandRequest) (*CommandResult, error) {
	return nil, c.why
}

func (c refusedClient) StartBackground(context.Context, *RunCommandRequest) (string, error) {
	return "", c.why
}

func (c refusedClient) GetProcessOutput(context.Context, string, *OutputOpts) (*ProcessOutput, error) {
	return nil, c.why
}

func (c refusedClient) KillProcess(context.Context, string) error { return c.why }

func (c refusedClient) ListProcesses(context.Context) ([]*ProcessInfo, error) { return nil, c.why }

func (c refusedClient) TouchProcesses(context.Context, []string) error { return c.why }
