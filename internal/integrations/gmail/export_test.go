// Copyright (c) 2025 Reliant Labs

package gmail

// SetMaxAttachmentBytes lowers attachment.get's cap for one test, so a test
// need not move 25 MiB to cross it; the returned func restores it.
func SetMaxAttachmentBytes(n int64) (restore func()) {
	old := maxAttachmentBytes
	maxAttachmentBytes = n
	return func() { maxAttachmentBytes = old }
}
