// Package modelpack packs a directory of model files as a ModelPack-style OCI
// artifact (the CNCF model-spec layout: one layer per file) and pushes it, so
// a model version is a digest the release ledger records like any image
// (docs/proposals/ml-workloads.md §3.5, ml-mvp.md §2.1).
//
// The manifest is a pure function of the files: no timestamp, no host, layers
// sorted by path. Re-pushing an unchanged directory yields the same digest,
// and an unchanged weight shard is the same blob across versions.
//
// The media type strings follow github.com/modelpack/model-spec as forge
// understands it; each is marked "(verify)" until checked against the
// spec's pinned release.
package modelpack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
)

const (
	// ArtifactType is the manifest's artifactType. (verify)
	ArtifactType = "application/vnd.cncf.model.manifest.v1+json"
	// ConfigMediaType is the model config blob's media type. (verify)
	ConfigMediaType = "application/vnd.cncf.model.config.v1+json"
	// MediaTypeWeight is a raw weight file layer. (verify)
	MediaTypeWeight = "application/vnd.cncf.model.weight.v1.raw"
	// MediaTypeWeightConfig is a raw config/tokenizer file layer. (verify)
	MediaTypeWeightConfig = "application/vnd.cncf.model.weight.config.v1.raw"
	// MediaTypeDoc is a raw documentation file layer. (verify)
	MediaTypeDoc = "application/vnd.cncf.model.doc.v1.raw"
	// MediaTypeCode is a raw code file layer. (verify)
	MediaTypeCode = "application/vnd.cncf.model.code.v1.raw"
	// AnnotationFilepath names the file a layer holds, relative to the
	// model directory. (verify)
	AnnotationFilepath = "org.cncf.model.filepath"
	// AnnotationModelName is forge's own manifest annotation: the declared
	// forge.Model name the artifact was pushed for.
	AnnotationModelName = "dev.forge.model.name"
)

// File is one file of a packed model.
type File struct {
	Path      string `json:"path"`
	MediaType string `json:"media_type"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	// Pickle marks a format that executes code on load (.bin, .pt, .pkl…):
	// safetensors is preferred (reliant-for-ml decision 31: warn, then gate).
	Pickle bool `json:"pickle,omitempty"`

	abs string
}

// Pack is a directory read for pushing: its files, classified and hashed.
type Pack struct {
	Name   string
	Files  []File
	Format string
	// Pickles are the files in a format that runs code when loaded.
	Pickles []string
}

var pickleExt = map[string]bool{".bin": true, ".pt": true, ".pth": true, ".pkl": true, ".pickle": true, ".ckpt": true}

var weightExt = map[string]bool{".safetensors": true, ".gguf": true, ".onnx": true, ".h5": true, ".msgpack": true, ".tflite": true}

// classify picks a file's layer media type from its name.
func classify(rel string) (mediaType string, pickle bool) {
	base := strings.ToLower(path.Base(rel))
	ext := path.Ext(base)
	switch {
	case pickleExt[ext]:
		return MediaTypeWeight, true
	case weightExt[ext]:
		return MediaTypeWeight, false
	case ext == ".py" || ext == ".sh":
		return MediaTypeCode, false
	case ext == ".md" || strings.HasPrefix(base, "license") || strings.HasPrefix(base, "readme") || strings.HasPrefix(base, "notice"):
		return MediaTypeDoc, false
	default:
		// config.json, generation_config.json, tokenizer files, chat
		// templates, vocab: everything that must change with the weights.
		return MediaTypeWeightConfig, false
	}
}

// Read walks dir and hashes every regular file. A symlink is refused, as the
// static-site packer refuses one: followed, it would ship whatever it points
// at on this machine. Dot-files and directories (.git, .cache) are skipped.
func Read(dir, name string) (Pack, error) {
	p := Pack{Name: name}
	info, err := os.Stat(dir)
	if err != nil {
		return p, err
	}
	if !info.IsDir() {
		return p, fmt.Errorf("%s is not a directory", dir)
	}
	err = filepath.WalkDir(dir, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, abs)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink: a model is packed from regular files only", rel)
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		dg, size, err := hashFile(abs)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		mt, pickle := classify(rel)
		p.Files = append(p.Files, File{Path: rel, MediaType: mt, Digest: dg, Size: size, Pickle: pickle, abs: abs})
		return nil
	})
	if err != nil {
		return p, err
	}
	if len(p.Files) == 0 {
		return p, fmt.Errorf("%s holds no files: refusing to push an empty model", dir)
	}
	sort.Slice(p.Files, func(i, j int) bool { return p.Files[i].Path < p.Files[j].Path })
	p.Format = format(p.Files)
	for _, f := range p.Files {
		if f.Pickle {
			p.Pickles = append(p.Pickles, f.Path)
		}
	}
	return p, nil
}

func format(files []File) string {
	for _, f := range files {
		switch strings.ToLower(path.Ext(f.Path)) {
		case ".safetensors":
			return "safetensors"
		case ".gguf":
			return "gguf"
		case ".onnx":
			return "onnx"
		}
	}
	for _, f := range files {
		if f.Pickle {
			return "pickle"
		}
	}
	return ""
}

func hashFile(abs string) (string, int64, error) {
	f, err := os.Open(abs)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), n, nil
}

// config is the model config blob. Field names follow model-spec's
// config (verify); only what forge knows is filled in.
type config struct {
	Descriptor struct {
		Name string `json:"name,omitempty"`
	} `json:"descriptor"`
	Config struct {
		Format string `json:"format,omitempty"`
	} `json:"config"`
	ModelFS struct {
		Type    string   `json:"type"`
		DiffIDs []string `json:"diffIds"`
	} `json:"modelfs"`
}

// manifestOf composes the config blob and manifest bytes. Pure: the same
// files always give the same bytes.
func manifestOf(p Pack) (configBlob, manifest []byte, err error) {
	var c config
	c.Descriptor.Name = p.Name
	c.Config.Format = p.Format
	c.ModelFS.Type = "layers"
	layers := make([]ocispec.Descriptor, 0, len(p.Files))
	for _, f := range p.Files {
		c.ModelFS.DiffIDs = append(c.ModelFS.DiffIDs, f.Digest)
		layers = append(layers, ocispec.Descriptor{
			MediaType: f.MediaType, Digest: digest.Digest(f.Digest), Size: f.Size,
			Annotations: map[string]string{AnnotationFilepath: f.Path},
		})
	}
	if configBlob, err = json.Marshal(c); err != nil {
		return nil, nil, err
	}
	m := ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: ArtifactType,
		Config:       content.NewDescriptorFromBytes(ConfigMediaType, configBlob),
		Layers:       layers,
	}
	if p.Name != "" {
		m.Annotations = map[string]string{AnnotationModelName: p.Name}
	}
	manifest, err = json.Marshal(m)
	return configBlob, manifest, err
}

// Push pushes every layer, the config and the manifest to target, streaming
// each file from disk, and returns the manifest descriptor: its digest is the
// model's identity. A blob the target already has is not sent again.
func Push(ctx context.Context, target content.Storage, p Pack) (ocispec.Descriptor, error) {
	configBlob, raw, err := manifestOf(p)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	for _, f := range p.Files {
		desc := ocispec.Descriptor{MediaType: f.MediaType, Digest: digest.Digest(f.Digest), Size: f.Size}
		if ok, err := target.Exists(ctx, desc); err == nil && ok {
			continue
		}
		if err := pushFile(ctx, target, desc, f.abs); err != nil {
			return ocispec.Descriptor{}, fmt.Errorf("push %s: %w", f.Path, err)
		}
	}
	cfg := content.NewDescriptorFromBytes(ConfigMediaType, configBlob)
	if err := pushBytes(ctx, target, cfg, configBlob); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("push model config: %w", err)
	}
	mdesc := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, raw)
	mdesc.ArtifactType = ArtifactType
	if err := pushBytes(ctx, target, mdesc, raw); err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("push model manifest: %w", err)
	}
	return mdesc, nil
}

func pushFile(ctx context.Context, target content.Pusher, desc ocispec.Descriptor, abs string) error {
	f, err := os.Open(abs)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	// The target verifies the digest, so a file that changed since Read
	// hashed it is refused rather than pushed under the old digest.
	if err := target.Push(ctx, desc, f); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return err
	}
	return nil
}

func pushBytes(ctx context.Context, target content.Pusher, desc ocispec.Descriptor, b []byte) error {
	if err := target.Push(ctx, desc, bytes.NewReader(b)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return err
	}
	return nil
}
