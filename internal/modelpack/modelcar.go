package modelpack

// Verifying a modelcar against its ModelPack (docs/proposals/ml-mvp.md §2.2).
//
// A forge.Model records two digests: the ModelPack (the model's identity) and
// the modelcar, the image KServe's modelcar runs, whose model files sit under
// /models (KServe's convention: the sidecar links /mnt/models to the modelcar
// container's /models). The digests are unrelated by construction, so a
// release could pair a modelcar holding other weights with the ModelPack it
// names. VerifyModelcar refuses that pairing: it reads the image's layers from
// the registry, applies them in order as a container runtime does (whiteouts
// and opaque directories included), and compares every regular file under
// /models with the ModelPack's file manifest by path, size and SHA-256.
//
// Streamed, never buffered: each layer is decompressed and walked as it
// arrives, every model file hashed as its tar entry passes, and every layer's
// bytes are checked against the layer digest before its listing is trusted.
// No layer digest or label can stand in for that read: a ModelPack layer is a
// raw file and a modelcar layer a tar of files, so their digests never
// coincide, and a label is a claim, not a proof. What makes a re-verification
// cheap is that a layer is content-addressed: its listing, once read, is the
// listing forever, so LayerCache remembers it by digest and a modelcar rebuilt
// on a new base, or cut into a second release, streams only the layers it has
// not met.

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/klauspost/compress/zstd"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
)

// ModelcarRoot is the directory a KServe modelcar image holds the model's
// files in (/models), relative to the image root.
const ModelcarRoot = "models"

// Docker's manifest media types, which a registry serves for an image built
// by `docker build` without the OCI exporter.
const (
	mediaTypeDockerManifest     = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerManifestList = "application/vnd.docker.distribution.manifest.list.v2+json"
)

// The changes a layer makes, as layerEntry.Op.
const (
	opFile     = "file"
	opDir      = "dir"
	opSymlink  = "symlink"
	opHardlink = "hardlink" // a hard link not resolved within its own layer
	opOther    = "other"
	opWhiteout = "whiteout"
	opOpaque   = "opaque"
)

// layerEntry is one change a layer makes at or under the walked directory.
// Path is relative to the image root, cleaned, with no leading slash.
type layerEntry struct {
	Op     string `json:"op"`
	Path   string `json:"path"`
	Size   int64  `json:"size,omitempty"`
	Digest string `json:"digest,omitempty"`
	Target string `json:"target,omitempty"`
}

// ManifestFiles reads the file manifest of the ModelPack desc names: every
// file's path, size and digest. A raw-file layer (what `forge ml model push`
// writes) is described by its descriptor and org.cncf.model.filepath alone,
// so nothing but the manifest is fetched. A tar layer (another packer's
// layout) is streamed and its regular files listed.
func ManifestFiles(ctx context.Context, src content.Fetcher, desc ocispec.Descriptor) ([]File, error) {
	raw, err := content.FetchAll(ctx, src, desc)
	if err != nil {
		return nil, fmt.Errorf("fetch ModelPack manifest: %w", err)
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("decode ModelPack manifest: %w", err)
	}
	byPath := map[string]File{}
	add := func(f File) error {
		if prev, dup := byPath[f.Path]; dup {
			return fmt.Errorf("ModelPack names %s twice (%s and %s)", f.Path, prev.Digest, f.Digest)
		}
		byPath[f.Path] = f
		return nil
	}
	for _, l := range m.Layers {
		switch {
		case strings.HasSuffix(l.MediaType, ".raw"):
			p := cleanPath(l.Annotations[AnnotationFilepath])
			if p == "" {
				return nil, fmt.Errorf("ModelPack layer %s (%s) has no %s annotation: forge cannot tell which file it is", l.Digest, l.MediaType, AnnotationFilepath)
			}
			if err := add(File{Path: p, MediaType: l.MediaType, Digest: l.Digest.String(), Size: l.Size}); err != nil {
				return nil, err
			}
		case isTarMediaType(l.MediaType):
			entries, err := streamLayer(ctx, src, l, "")
			if err != nil {
				return nil, fmt.Errorf("ModelPack layer %s: %w", l.Digest, err)
			}
			for _, e := range entries {
				switch e.Op {
				case opFile:
					if err := add(File{Path: e.Path, MediaType: l.MediaType, Digest: e.Digest, Size: e.Size}); err != nil {
						return nil, err
					}
				case opDir:
				default:
					return nil, fmt.Errorf("ModelPack layer %s holds %s, which is not a regular file", l.Digest, e.Path)
				}
			}
		default:
			return nil, fmt.Errorf("ModelPack layer %s has media type %q: forge reads raw-file and tar model layers only", l.Digest, l.MediaType)
		}
	}
	if len(byPath) == 0 {
		return nil, fmt.Errorf("ModelPack manifest lists no files")
	}
	files := make([]File, 0, len(byPath))
	for _, f := range byPath {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// VerifyModelcar proves the modelcar image desc names holds exactly want under
// /models: every file present with the same size and digest, and no other
// file beside them except a dot-file, which a ModelPack never packs (Read). An
// index is verified platform by platform (attestation manifests skipped). The
// error names the first differing file, by path. cache may be nil.
func VerifyModelcar(ctx context.Context, src content.Fetcher, desc ocispec.Descriptor, want []File, cache *LayerCache) error {
	switch desc.MediaType {
	case ocispec.MediaTypeImageManifest, mediaTypeDockerManifest:
		return verifyModelcarImage(ctx, src, desc, want, cache)
	case ocispec.MediaTypeImageIndex, mediaTypeDockerManifestList:
		raw, err := content.FetchAll(ctx, src, desc)
		if err != nil {
			return fmt.Errorf("fetch modelcar index: %w", err)
		}
		var idx ocispec.Index
		if err := json.Unmarshal(raw, &idx); err != nil {
			return fmt.Errorf("decode modelcar index: %w", err)
		}
		images := 0
		for _, m := range idx.Manifests {
			if m.Annotations["vnd.docker.reference.type"] == "attestation-manifest" || (m.Platform != nil && m.Platform.OS == "unknown") {
				continue
			}
			if m.MediaType != ocispec.MediaTypeImageManifest && m.MediaType != mediaTypeDockerManifest {
				return fmt.Errorf("modelcar index entry %s has media type %q: forge verifies image manifests only", m.Digest, m.MediaType)
			}
			images++
			if err := verifyModelcarImage(ctx, src, m, want, cache); err != nil {
				if m.Platform != nil {
					return fmt.Errorf("platform %s/%s: %w", m.Platform.OS, m.Platform.Architecture, err)
				}
				return err
			}
		}
		if images == 0 {
			return fmt.Errorf("modelcar index %s lists no image", desc.Digest)
		}
		return nil
	default:
		return fmt.Errorf("modelcar %s has media type %q, not an image manifest or index", desc.Digest, desc.MediaType)
	}
}

func verifyModelcarImage(ctx context.Context, src content.Fetcher, desc ocispec.Descriptor, want []File, cache *LayerCache) error {
	raw, err := content.FetchAll(ctx, src, desc)
	if err != nil {
		return fmt.Errorf("fetch modelcar manifest: %w", err)
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("decode modelcar manifest: %w", err)
	}
	var layers [][]layerEntry
	for _, l := range m.Layers {
		entries, ok := cache.get(l.Digest.String())
		if !ok {
			if entries, err = streamLayer(ctx, src, l, ModelcarRoot); err != nil {
				return fmt.Errorf("modelcar layer %s: %w", l.Digest, err)
			}
			cache.put(l.Digest.String(), entries)
		}
		layers = append(layers, entries)
	}
	return compareModelFiles(want, mergeLayers(layers))
}

// streamLayer fetches layer l, checks its bytes against its digest, and
// returns the changes it makes at or under root ("" for the whole layer).
func streamLayer(ctx context.Context, src content.Fetcher, l ocispec.Descriptor, root string) ([]layerEntry, error) {
	if !isTarMediaType(l.MediaType) {
		return nil, fmt.Errorf("media type %q is not a tar layer forge can read", l.MediaType)
	}
	rc, err := src.Fetch(ctx, l)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	vr := content.NewVerifyReader(rc, l)
	var r io.Reader = vr
	switch {
	case strings.HasSuffix(l.MediaType, "zstd"):
		zr, err := zstd.NewReader(vr)
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		r = zr
	case strings.HasSuffix(l.MediaType, "gzip"):
		gz, err := gzip.NewReader(vr)
		if err != nil {
			return nil, err
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}
	entries, err := walkLayer(r, root)
	if err != nil {
		return nil, err
	}
	// Read to the end, so the digest covers every byte the listing came from.
	if _, err := io.Copy(io.Discard, r); err != nil {
		return nil, err
	}
	if _, err := io.Copy(io.Discard, vr); err != nil {
		return nil, err
	}
	if err := vr.Verify(); err != nil {
		return nil, err
	}
	return entries, nil
}

// isTarMediaType reports whether a layer is a (possibly compressed) tar: an
// image's filesystem layer, or a model-spec tar layer.
func isTarMediaType(mt string) bool {
	for _, s := range []string{".tar", ".tar+gzip", ".tar+zstd", ".tar.gzip", ".tar.zstd", ".diff.tar.gzip"} {
		if strings.HasSuffix(mt, s) {
			return true
		}
	}
	return false
}

// walkLayer lists the changes a tar layer makes at or under root, hashing
// each regular file there as its entry streams past. Entries elsewhere are
// skipped unread (the tar reader discards them).
func walkLayer(r io.Reader, root string) ([]layerEntry, error) {
	tr := tar.NewReader(r)
	var out []layerEntry
	files := map[string]layerEntry{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read layer: %w", err)
		}
		p := cleanPath(h.Name)
		if p == "" {
			continue
		}
		dir, base := path.Split(p)
		dir = strings.TrimSuffix(dir, "/")
		if base == ".wh..wh..opq" {
			if touches(root, dir) {
				out = append(out, layerEntry{Op: opOpaque, Path: dir})
			}
			continue
		}
		if strings.HasPrefix(base, ".wh.") {
			if gone := path.Join(dir, strings.TrimPrefix(base, ".wh.")); touches(root, gone) {
				out = append(out, layerEntry{Op: opWhiteout, Path: gone})
			}
			continue
		}
		if !within(root, p) {
			continue
		}
		e := layerEntry{Path: p}
		switch h.Typeflag {
		case tar.TypeReg:
			hash := sha256.New()
			n, err := io.Copy(hash, tr)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", p, err)
			}
			e.Op, e.Size, e.Digest = opFile, n, "sha256:"+hex.EncodeToString(hash.Sum(nil))
			files[p] = e
		case tar.TypeLink:
			// A hard link shares an earlier entry's content in the same layer.
			if target, ok := files[cleanPath(h.Linkname)]; ok {
				e.Op, e.Size, e.Digest = opFile, target.Size, target.Digest
				files[p] = e
			} else {
				e.Op, e.Target = opHardlink, "/"+cleanPath(h.Linkname)
			}
		case tar.TypeDir:
			e.Op = opDir
		case tar.TypeSymlink:
			e.Op, e.Target = opSymlink, h.Linkname
		default:
			e.Op = opOther
		}
		out = append(out, e)
	}
}

// cleanPath is a tar or annotation path relative to the image root: no
// leading "/" or "./", cleaned. The root itself is "".
func cleanPath(p string) string {
	p = path.Clean("/" + p)
	return strings.TrimPrefix(p, "/")
}

// within reports whether p is root or under it ("" holds everything).
func within(root, p string) bool {
	return root == "" || p == root || strings.HasPrefix(p, root+"/")
}

// touches reports whether removing p can remove something within root: p is
// within root, or root is within p.
func touches(root, p string) bool {
	return within(root, p) || within(p, root)
}

// mergeLayers applies layers bottom to top, as an overlay filesystem does,
// and returns what is left by path. A whiteout or opaque marker removes what
// lower layers hold, never what its own layer adds.
func mergeLayers(layers [][]layerEntry) map[string]layerEntry {
	state := map[string]layerEntry{}
	removeUnder := func(dir string, self bool) {
		for p := range state {
			if (self && p == dir) || (p != dir && within(dir, p)) {
				delete(state, p)
			}
		}
	}
	for _, entries := range layers {
		for _, e := range entries {
			switch e.Op {
			case opWhiteout:
				removeUnder(e.Path, true)
			case opOpaque:
				removeUnder(e.Path, false)
			}
		}
		for _, e := range entries {
			switch e.Op {
			case opWhiteout, opOpaque:
				continue
			case opDir:
				if prev, ok := state[e.Path]; ok && prev.Op == opDir {
					continue
				}
			default:
				if e.Op == opHardlink {
					// The target may be in a lower layer. Resolve now, not
					// after all layers: later replacements must not change
					// the bytes this link shares with its current target.
					if target, ok := state[cleanPath(e.Target)]; ok && target.Op == opFile {
						e.Op, e.Size, e.Digest, e.Target = opFile, target.Size, target.Digest, ""
					}
				}
				removeUnder(e.Path, false) // a file replaces a directory
			}
			state[e.Path] = e
		}
	}
	return state
}

// compareModelFiles checks the merged image against the ModelPack's files and
// names the first differing path.
func compareModelFiles(want []File, image map[string]layerEntry) error {
	if root, ok := image[ModelcarRoot]; ok && root.Op != opDir {
		return fmt.Errorf("/%s is a %s, not a directory: a modelcar holds its model files in /%s", ModelcarRoot, root.Op, ModelcarRoot)
	}
	got := map[string]layerEntry{}
	for p, e := range image {
		if rel, ok := strings.CutPrefix(p, ModelcarRoot+"/"); ok && e.Op != opDir {
			got[rel] = e
		}
	}
	if len(got) == 0 {
		return fmt.Errorf("the modelcar holds no files under /%s; the ModelPack has %d", ModelcarRoot, len(want))
	}
	wantBy := map[string]File{}
	paths := make([]string, 0, len(want)+len(got))
	for _, f := range want {
		wantBy[f.Path] = f
		paths = append(paths, f.Path)
	}
	for p := range got {
		if _, ok := wantBy[p]; !ok {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var problems []string
	for _, p := range paths {
		w, inPack := wantBy[p]
		g, inCar := got[p]
		shown := "/" + ModelcarRoot + "/" + p
		switch {
		case !inCar:
			problems = append(problems, fmt.Sprintf("%s is missing from the modelcar (the ModelPack has %s, %d bytes)", shown, w.Digest, w.Size))
		case !inPack:
			if hidden(p) {
				continue
			}
			problems = append(problems, fmt.Sprintf("the modelcar holds %s, which the ModelPack does not", shown))
		case g.Op == opSymlink:
			problems = append(problems, fmt.Sprintf("%s is a symlink to %s in the modelcar, not the regular file the ModelPack holds", shown, g.Target))
		case g.Op == opHardlink:
			if within(ModelcarRoot, cleanPath(g.Target)) {
				problems = append(problems, fmt.Sprintf("%s is a hard link to %s, which is not an available regular file in the modelcar", shown, g.Target))
			} else {
				problems = append(problems, fmt.Sprintf("%s is a hard link to %s, outside /%s, in the modelcar", shown, g.Target, ModelcarRoot))
			}
		case g.Op != opFile:
			problems = append(problems, fmt.Sprintf("%s is not a regular file in the modelcar", shown))
		case g.Digest != w.Digest || g.Size != w.Size:
			problems = append(problems, fmt.Sprintf("%s differs: the modelcar holds %s (%d bytes), the ModelPack %s (%d bytes)", shown, g.Digest, g.Size, w.Digest, w.Size))
		}
	}
	switch len(problems) {
	case 0:
		return nil
	case 1:
		return fmt.Errorf("%s", problems[0])
	default:
		return fmt.Errorf("%s (and %d more differing files)", problems[0], len(problems)-1)
	}
}

// hidden reports whether any element of p starts with ".": Read never packs
// such a file, so a modelcar may carry one the ModelPack lacks.
func hidden(p string) bool {
	for _, el := range strings.Split(p, "/") {
		if strings.HasPrefix(el, ".") {
			return true
		}
	}
	return false
}
