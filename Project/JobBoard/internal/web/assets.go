package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

const (
	assetPrefix       = "/assets/"
	assetCacheControl = "public, max-age=31536000, immutable"
	assetHashLength   = 16
)

var assetTypes = map[string]string{
	".js":  "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8",
}

//go:embed assets
var assetFiles embed.FS

type asset struct {
	contentType string
	content     []byte
}

type assetSet struct {
	urls   map[string]string
	served map[string]asset
}

func loadAssets(files fs.FS) (assetSet, error) {
	entries, err := fs.ReadDir(files, "assets")
	if err != nil {
		return assetSet{}, fmt.Errorf("web: list assets: %w", err)
	}
	set := assetSet{urls: map[string]string{}, served: map[string]asset{}}
	for _, entry := range entries {
		name := entry.Name()
		ext := path.Ext(name)
		contentType, ok := assetTypes[ext]
		if !ok {
			return assetSet{}, fmt.Errorf("web: asset %s has no known content type", name)
		}
		content, err := fs.ReadFile(files, "assets/"+name)
		if err != nil {
			return assetSet{}, fmt.Errorf("web: read asset %s: %w", name, err)
		}
		sum := sha256.Sum256(content)
		hashed := strings.TrimSuffix(name, ext) + "." + hex.EncodeToString(sum[:])[:assetHashLength] + ext
		set.urls[name] = assetPrefix + hashed
		set.served[hashed] = asset{contentType: contentType, content: content}
	}
	return set, nil
}

func (a assetSet) url(name string) (string, error) {
	u, ok := a.urls[name]
	if !ok {
		return "", fmt.Errorf("no asset %q", name)
	}
	return u, nil
}

func (a assetSet) serve(w http.ResponseWriter, r *http.Request) {
	found, ok := a.served[r.PathValue("file")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", found.contentType)
	h.Set("Cache-Control", assetCacheControl)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(found.content)
}
