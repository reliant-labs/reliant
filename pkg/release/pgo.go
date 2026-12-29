package release

import "fmt"

// PGOOff is what an [ImagePGO] records for a binary built without its
// committed profile.
const PGOOff = "off"

// MaxPGOBinaries is the most binaries one release records PGO for.
const MaxPGOBinaries = 256

// ImagePGO is the profile-guided optimization of one image's Go binaries.
type ImagePGO struct {
	// Binaries maps each binary's main package ("./cmd/app") to the sha256
	// digest of the default.pgo it was compiled with, or [PGOOff] when it
	// has a committed profile and was compiled without it. A binary with no
	// committed profile is absent.
	Binaries map[string]string `json:"binaries"`
}

// ValidatePGO checks a release's PGO record.
func ValidatePGO(m map[string]ImagePGO) error {
	n := 0
	for image, p := range m {
		if image == "" {
			return fmt.Errorf("%w: pgo names no image", ErrInvalid)
		}
		for pkg, v := range p.Binaries {
			if n++; n > MaxPGOBinaries {
				return fmt.Errorf("%w: pgo records more than %d binaries", ErrInvalid, MaxPGOBinaries)
			}
			if pkg == "" || (v != PGOOff && !ValidDigest(v)) {
				return fmt.Errorf("%w: pgo of image %q: %q is %q, want %q or a sha256 digest", ErrInvalid, image, pkg, v, PGOOff)
			}
		}
	}
	return nil
}
