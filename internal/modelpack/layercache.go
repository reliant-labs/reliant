package modelpack

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// layerCacheVersion is bumped whenever layerEntry or how a layer is walked
// changes, so a listing written by another forge is never read as this one's.
const layerCacheVersion = 1

// LayerCache remembers what each modelcar layer holds under /models, by the
// layer's digest. A layer is content-addressed and its bytes were checked
// against that digest before the listing was written, so a listing is valid
// for as long as the digest names the layer: forever. A nil *LayerCache
// remembers nothing, and a cache that cannot be read or written only costs
// the stream it would have saved.
type LayerCache struct {
	dir string
}

// NewLayerCache is a cache kept in dir.
func NewLayerCache(dir string) *LayerCache { return &LayerCache{dir: dir} }

// DefaultLayerCache is the machine's cache, <UserCacheDir>/forge/modelcar-layers,
// beside forge's other machine-wide caches; nil when there is no cache dir.
func DefaultLayerCache() *LayerCache {
	base, err := os.UserCacheDir()
	if err != nil {
		return nil
	}
	return NewLayerCache(filepath.Join(base, "forge", "modelcar-layers"))
}

type layerCacheFile struct {
	Version int          `json:"version"`
	Root    string       `json:"root"`
	Entries []layerEntry `json:"entries"`
}

func (c *LayerCache) file(digest string) (string, bool) {
	algo, hex, ok := strings.Cut(digest, ":")
	if c == nil || !ok || algo != "sha256" || len(hex) != 64 || strings.ContainsAny(hex, `/\.`) {
		return "", false
	}
	return filepath.Join(c.dir, algo+"-"+hex+".json"), true
}

func (c *LayerCache) get(digest string) ([]layerEntry, bool) {
	p, ok := c.file(digest)
	if !ok {
		return nil, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var f layerCacheFile
	if json.Unmarshal(raw, &f) != nil || f.Version != layerCacheVersion || f.Root != ModelcarRoot {
		return nil, false
	}
	return f.Entries, true
}

func (c *LayerCache) put(digest string, entries []layerEntry) {
	p, ok := c.file(digest)
	if !ok {
		return
	}
	raw, err := json.Marshal(layerCacheFile{Version: layerCacheVersion, Root: ModelcarRoot, Entries: entries})
	if err != nil || os.MkdirAll(c.dir, 0o755) != nil {
		return
	}
	tmp, err := os.CreateTemp(c.dir, ".layer-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(raw)
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), p) != nil {
		_ = os.Remove(tmp.Name())
	}
}
