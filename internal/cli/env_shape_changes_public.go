package cli

import "github.com/reliant-labs/forge/pkg/release"

// checkPrivateChanges refuses publication before a reader can strip the
// declaration or record private changes it would serve to browsers.
func checkPrivateChanges(shape release.Shape, reader *release.BundleReader) error {
	return reader.CheckPrivateChanges(shape)
}
