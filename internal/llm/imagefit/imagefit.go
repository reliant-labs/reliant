// Copyright (c) 2025 Reliant Labs

// Package imagefit fits the images of one model request within the per-image
// limits providers apply.
//
// Anthropic takes images up to 8000px on a side and MaxEncodedBytes in size,
// and once a request holds more than 20 image (and, on Vertex and Bedrock,
// document) blocks, every image in it must be at most 3000px on a side. Every
// request re-sends the whole history, so one image over a limit is refused on
// every later turn and wedges the chat: a chat that accumulated 21 images with
// one large screenshot among them (prod obs d25b380e, trace a4285b4a: "At
// least one of the image dimensions exceed max allowed size for many-image
// requests: 3000 pixels"), or a user attachment under the 10MB upload cap
// whose base64 is over the provider's ceiling ("image exceeds 10 MB maximum:
// 12837720 bytes > 10485760 bytes").
//
// The stored history is never changed: the large image stays what the user or
// tool produced, and only the copy a request sends is downscaled. Downscaling
// is deterministic, so every turn sends the same bytes and the provider's
// prompt cache keeps matching.
//
// Only an image fitting can verify is touched: one declared as a format
// providers take (JPEG, PNG, GIF, WebP) whose bytes decode as that format and
// that is a single frame. It is written back in its own format when that fits,
// and as JPEG otherwise (WebP has no Go encoder). An image over the pixel
// limits that fitting cannot verify — a mislabelled or animated one, one too
// large to decode safely — is sent exactly as stored, and the provider judges
// it as it did before. One over MaxEncodedBytes is certain to be refused, so
// it is left out of the request and replaced by a note saying so: the model
// loses one image rather than the user losing the chat.
package imagefit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"sync"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register the WebP decoder, so an oversized WebP is recognized and logged

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
)

const (
	// ManyImageThreshold is how many image and document blocks one request
	// may carry before the stricter per-image limit applies to all of them.
	// Anthropic counts every image block in the request, earlier turns and
	// tool results included; on Vertex and Bedrock documents count too, so
	// they are counted here as well.
	ManyImageThreshold = 20

	// ManyImageMaxDimension is the largest width or height an image may have
	// in a request over ManyImageThreshold. Anthropic downsamples far below
	// this before the model sees an image, so nothing the model could read is
	// lost; the other providers we route downsample at least as far.
	ManyImageMaxDimension = 3000

	// MaxDimension is the largest width or height an image may have in any
	// request: Anthropic refuses an image over 8000px on a side.
	MaxDimension = 8000

	// MaxEncodedBytes is the largest image, raw, every provider we route
	// accepts: Anthropic documents a 5MiB ceiling on an image's base64, and
	// base64 is 4/3 of raw. A larger image is downscaled to fit, so nothing
	// the model could read is lost: Anthropic downsamples any image to about
	// 1568px on its long side before the model sees it.
	MaxEncodedBytes = 5 * 1024 * 1024 * 3 / 4

	// MaxSourceBytes is the largest stored image fitting reads. It bounds the
	// hashing and decoding one image costs; a larger one is sent unchanged.
	MaxSourceBytes = 32 * 1024 * 1024

	// maxDecodePixels and maxDecodeSide bound the images fitting decodes.
	// image.Decode allocates the whole raster its header declares, and the
	// header is whatever the bytes say: a few hundred bytes claiming
	// 100000x100000 would ask for 40GB and take the worker down. Fitting
	// reads the header alone (image.DecodeConfig) and decodes nothing over
	// either bound. 50MP (200MB as 8-bit RGBA) is above any real photo or
	// screenshot (an 8000x6000 photo is 48MP), and 16384 a side bounds an
	// elongated image whose area alone passes; no provider takes a side over
	// 8000px anyway, so nothing sendable is refused here.
	maxDecodePixels = 50_000_000
	maxDecodeSide   = 16384
)

// formatOf maps the MIME types drivers send as image blocks, and that
// providers accept, to the format image.DecodeConfig names for them.
var formatOf = map[string]string{
	"image/jpeg": "jpeg",
	"image/png":  "png",
	"image/gif":  "gif",
	"image/webp": "webp",
}

// ForRequest returns msgs with every image fit for one request: each image
// over MaxEncodedBytes, or larger than MaxDimension on a side (and, when the
// request carries more than ManyImageThreshold image and document blocks,
// ManyImageMaxDimension), is downscaled to fit, in its own format when it fits
// and as JPEG otherwise. An image over the pixel limits that cannot be
// verified or downscaled is sent unchanged; one over MaxEncodedBytes is
// replaced by a note, since the provider would refuse the whole request.
//
// The input is not modified; a message whose parts change is copied, and msgs
// itself is returned when nothing changes.
func ForRequest(ctx context.Context, msgs []message.Message) []message.Message {
	maxSide := MaxDimension
	if countMedia(msgs) > ManyImageThreshold {
		maxSide = ManyImageMaxDimension
	}
	var out []message.Message
	for i := range msgs {
		parts, changed := fitParts(ctx, msgs[i].Parts, maxSide)
		if !changed {
			continue
		}
		if out == nil {
			out = append([]message.Message(nil), msgs...)
		}
		out[i].Parts = parts
	}
	if out == nil {
		return msgs
	}
	return out
}

// countMedia counts the blocks a driver encodes as an image or a document:
// a message's own binary parts and its tool results' binary parts.
func countMedia(msgs []message.Message) int {
	n := 0
	for i := range msgs {
		for _, part := range msgs[i].Parts {
			switch p := part.(type) {
			case message.BinaryContent:
				n++
			case message.ToolResult:
				n += len(p.BinaryParts)
			}
		}
	}
	return n
}

// fitParts fits the images among parts to maxSide. It returns a new slice, and
// true, only when one of them changed. An image left out of a tool result is
// named in the result's text; one left out of a message is replaced by text.
func fitParts(ctx context.Context, parts []message.ContentPart, maxSide int) ([]message.ContentPart, bool) {
	var out []message.ContentPart
	set := func(i int, p message.ContentPart) {
		if out == nil {
			out = append([]message.ContentPart(nil), parts...)
		}
		out[i] = p
	}
	for i, part := range parts {
		switch p := part.(type) {
		case message.BinaryContent:
			switch fit, res := fitBinary(ctx, p, maxSide); res {
			case fitted:
				set(i, fit)
			case omitted:
				set(i, message.TextContent{Text: omittedNote(p)})
			}
		case message.ToolResult:
			changed := false
			binary := make([]message.BinaryContent, 0, len(p.BinaryParts))
			var notes []string
			for _, bp := range p.BinaryParts {
				switch fit, res := fitBinary(ctx, bp, maxSide); res {
				case fitted:
					binary, changed = append(binary, fit), true
				case omitted:
					notes, changed = append(notes, omittedNote(bp)), true
				default:
					binary = append(binary, bp)
				}
			}
			if changed {
				p.BinaryParts = binary
				for _, note := range notes {
					p.Content += "\n" + note
				}
				set(i, p)
			}
		}
	}
	return out, out != nil
}

// omittedNote is the text sent in place of an image left out of a request, so
// the model knows one was there and can say so.
func omittedNote(part message.BinaryContent) string {
	return fmt.Sprintf("<system>An attached image (%s, %.1fMB) was left out of this request: it is over the %.2fMB the model accepts and could not be downscaled. Ask for a smaller copy (under %.2fMB) if you need to see it.</system>",
		part.MIMEType, float64(len(part.Data))/(1024*1024), float64(MaxEncodedBytes)/(1024*1024), float64(MaxEncodedBytes)/(1024*1024))
}

// result is what fitBinary did with an image.
type result int

const (
	kept    result = iota // send it as stored
	fitted                // send the downscaled copy
	omitted               // leave it out: the provider would refuse it
)

// fitBinary fits part within MaxEncodedBytes and maxSide on a side, returning
// the downscaled copy and fitted when it had to and could. An image over the
// pixel limits that cannot be fit is kept; one over MaxEncodedBytes is
// omitted, because the provider would refuse it on this and every later turn.
func fitBinary(ctx context.Context, part message.BinaryContent, maxSide int) (message.BinaryContent, result) {
	want, ok := formatOf[part.MIMEType]
	if !ok || len(part.Data) == 0 {
		return part, kept // not sent as an image block
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(part.Data))
	overBytes := len(part.Data) > MaxEncodedBytes
	overSide := err == nil && (cfg.Width > maxSide || cfg.Height > maxSide)
	if !overBytes && !overSide {
		return part, kept
	}

	attrs := []any{"mime_type", part.MIMEType, "format", format, "width", cfg.Width, "height", cfg.Height, "bytes", len(part.Data), "max_side", maxSide}
	unfit := func(why string) (message.BinaryContent, result) {
		if overBytes {
			logging.WarnContext(ctx, "[imagefit] Leaving an image over the provider's size limit out of the request: "+why, attrs...)
			return part, omitted
		}
		logging.WarnContext(ctx, "[imagefit] Sending an image over the provider's pixel limit unchanged: "+why, attrs...)
		return part, kept
	}
	switch {
	case err != nil:
		return unfit("its bytes do not decode as an image")
	case format != want:
		return unfit("its bytes are not its declared format")
	case len(part.Data) > MaxSourceBytes:
		return unfit(fmt.Sprintf("it is over %d bytes", MaxSourceBytes))
	case cfg.Width > maxDecodeSide || cfg.Height > maxDecodeSide || int64(cfg.Width)*int64(cfg.Height) > maxDecodePixels:
		return unfit("it is too large to decode safely")
	case !isStatic(format, part.Data):
		return unfit("it is animated, and writing it back would keep one frame")
	}

	fit, err := cachedDownscale(ctx, part.Data, format, cfg.Width, cfg.Height, maxSide)
	if err != nil {
		return unfit(err.Error())
	}
	logging.DebugContext(ctx, "[imagefit] Downscaled an image for a request", append(attrs, "out_bytes", len(fit.data), "out_mime_type", fit.mimeType)...)
	part.Data, part.MIMEType = fit.data, fit.mimeType
	return part, fitted
}

// isStatic reports whether an image of format is a single frame, so that
// downscaling it loses nothing of what it is. Go's WebP decoder refuses an
// animated WebP, so one never decodes.
func isStatic(format string, data []byte) bool {
	switch format {
	case "png":
		return !isAnimatedPNG(data)
	case "gif":
		return isStaticGIF(data)
	}
	return true
}

// isAnimatedPNG reports whether data carries an APNG animation control chunk,
// which precedes the image data.
func isAnimatedPNG(data []byte) bool {
	const sigLen = 8
	for i := sigLen; i+8 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i:]))
		switch string(data[i+4 : i+8]) {
		case "acTL":
			return true
		case "IDAT":
			return false
		}
		if n < 0 || n > len(data) {
			return true // malformed: do not rewrite it
		}
		i += 12 + n
	}
	return true
}

// isStaticGIF reports whether data is a well-formed GIF of exactly one frame,
// walking its blocks without decoding any pixels.
func isStaticGIF(d []byte) bool {
	const headerLen = 13 // signature, version and logical screen descriptor
	if len(d) < headerLen {
		return false
	}
	i := headerLen
	if d[10]&0x80 != 0 {
		i += 3 << (d[10]&7 + 1) // global color table
	}
	frames := 0
	for i < len(d) {
		switch d[i] {
		case 0x3B: // trailer
			return frames == 1
		case 0x21: // extension: introducer, label, then sub-blocks
			i += 2
		case 0x2C: // image descriptor
			if frames++; frames > 1 || i+10 > len(d) {
				return false
			}
			flags := d[i+9]
			i += 10
			if flags&0x80 != 0 {
				i += 3 << (flags&7 + 1) // local color table
			}
			i++ // LZW minimum code size
		default:
			return false
		}
		for { // sub-blocks, ended by a zero-length one
			if i >= len(d) {
				return false
			}
			n := int(d[i])
			i += 1 + n
			if n == 0 {
				break
			}
		}
	}
	return frames == 1
}

var (
	// cache keeps recent results by the source's hash: every turn of a chat
	// re-sends the same history, and decoding and resampling a large image
	// is far costlier than hashing it. Bounded by cacheMaxBytes of output.
	cacheMu    sync.Mutex
	cache      = map[[sha256.Size]byte]downscaled{}
	cacheOrder [][sha256.Size]byte
	cacheBytes int

	// work bounds how many images are decoded at once: a decoded image of
	// maxDecodePixels is 200MB, and many chats call models at once on one
	// worker.
	work = make(chan struct{}, 2)

	// decode is image.Decode; a test replaces it to prove what is never
	// decoded.
	decode = image.Decode
)

const cacheMaxBytes = 64 * 1024 * 1024

// downscaled is an image fit to a request and the MIME type it is encoded as.
type downscaled struct {
	data     []byte
	mimeType string
}

func cachedDownscale(ctx context.Context, data []byte, format string, w, h, maxSide int) (downscaled, error) {
	// One image is fit differently to each side limit, so the limit is part
	// of the key.
	sum := sha256.New()
	sum.Write(data)
	_ = binary.Write(sum, binary.BigEndian, int64(maxSide))
	var key [sha256.Size]byte
	sum.Sum(key[:0])

	cacheMu.Lock()
	res, ok := cache[key]
	cacheMu.Unlock()
	if ok {
		return res, nil
	}

	select {
	case work <- struct{}{}:
	case <-ctx.Done():
		return downscaled{}, ctx.Err()
	}
	res, err := downscale(data, format, w, h, maxSide)
	<-work
	if err != nil {
		return downscaled{}, err
	}

	cacheMu.Lock()
	defer cacheMu.Unlock()
	if _, ok := cache[key]; !ok && len(res.data) <= cacheMaxBytes {
		for cacheBytes+len(res.data) > cacheMaxBytes && len(cacheOrder) > 0 {
			oldest := cacheOrder[0]
			cacheOrder = cacheOrder[1:]
			cacheBytes -= len(cache[oldest].data)
			delete(cache, oldest)
		}
		cache[key] = res
		cacheOrder = append(cacheOrder, key)
		cacheBytes += len(res.data)
	}
	return res, nil
}

// smallerSides are the sides tried, in order, below the first one for an
// image whose encoding is over MaxEncodedBytes. Anthropic downsamples an
// image to about 1568px on its long side, so none of them loses detail the
// model would have seen.
var smallerSides = []int{2000, 1500, 1000}

// fitSides are the long sides tried in order for a w x h image fit within
// maxSide: the largest that fits, then each of smallerSides below it.
func fitSides(w, h, maxSide int) []int {
	first := min(max(w, h), maxSide)
	sides := []int{first}
	for _, side := range smallerSides {
		if side < first {
			sides = append(sides, side)
		}
	}
	return sides
}

// jpegQualities are tried in order at each size of a JPEG.
var jpegQualities = []int{90, 80, 65}

// downscale resamples data, a w x h image of format, to fit within maxSide
// and encodes it no larger than MaxEncodedBytes: in its own format at the
// largest size that fits, else as JPEG (WebP has no Go encoder, and a large
// photo saved as PNG may not fit at any size). The caller has checked w and h
// against the decode budget.
func downscale(data []byte, format string, w, h, maxSide int) (downscaled, error) {
	src, _, err := decode(bytes.NewReader(data))
	if err != nil {
		return downscaled{}, fmt.Errorf("decode: %w", err)
	}
	var pal color.Palette
	if p, ok := src.(*image.Paletted); ok {
		pal = p.Palette
	}
	if b := src.Bounds(); b != image.Rect(0, 0, w, h) {
		// A GIF's frame may cover part of its canvas: scale the canvas.
		canvas := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.Draw(canvas, b, src, b.Min, draw.Src)
		src = canvas
	}
	scaled := func(side int) (image.Image, bool) {
		tw, th := targetSize(w, h, side)
		if tw == w && th == h {
			return src, false
		}
		dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
		return dst, true
	}

	sides := fitSides(w, h, maxSide)
	if format != "webp" {
		for _, side := range sides {
			img, resized := scaled(side)
			if !resized && format != "jpeg" {
				continue // a lossless re-encode at the same size is no smaller
			}
			out, err := encode(img, format, pal)
			if err != nil {
				return downscaled{}, err
			}
			if out != nil {
				return downscaled{data: out, mimeType: "image/" + format}, nil
			}
		}
	}
	if format != "jpeg" {
		for _, side := range sides {
			img, _ := scaled(side)
			out, err := encode(onWhite(img), "jpeg", nil)
			if err != nil {
				return downscaled{}, err
			}
			if out != nil {
				return downscaled{data: out, mimeType: "image/jpeg"}, nil
			}
		}
	}
	return downscaled{}, fmt.Errorf("still over %d bytes at %dpx", MaxEncodedBytes, sides[len(sides)-1])
}

// onWhite flattens img onto white, as JPEG has no transparency: without it a
// transparent pixel would encode as black.
func onWhite(img image.Image) image.Image {
	b := img.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, image.White, image.Point{}, draw.Src)
	draw.Draw(dst, b, img, b.Min, draw.Over)
	return dst
}

// encode writes img in format, returning nil when every encoding is over
// MaxEncodedBytes. pal is the source's palette, if it had one.
func encode(img image.Image, format string, pal color.Palette) ([]byte, error) {
	var buf bytes.Buffer
	fits := func() []byte {
		if buf.Len() > MaxEncodedBytes {
			return nil
		}
		return buf.Bytes()
	}
	switch format {
	case "jpeg":
		for _, q := range jpegQualities {
			buf.Reset()
			if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: q}); err != nil {
				return nil, fmt.Errorf("encode jpeg: %w", err)
			}
			if out := fits(); out != nil {
				return out, nil
			}
		}
		return nil, nil
	case "png":
		if err := png.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("encode png: %w", err)
		}
		return fits(), nil
	case "gif":
		if len(pal) > 0 {
			// Keep the source's colors, its transparent one included: a
			// paletted image is written with its own palette.
			pm := image.NewPaletted(img.Bounds(), pal)
			draw.FloydSteinberg.Draw(pm, pm.Bounds(), img, img.Bounds().Min)
			img = pm
		}
		if err := gif.Encode(&buf, img, &gif.Options{NumColors: 256, Drawer: draw.FloydSteinberg}); err != nil {
			return nil, fmt.Errorf("encode gif: %w", err)
		}
		return fits(), nil
	}
	return nil, errors.New("no encoder for " + format)
}

// targetSize scales w x h to fit within limit on both sides, keeping the
// aspect ratio. Neither side drops below 1px.
func targetSize(w, h, limit int) (int, int) {
	if w <= limit && h <= limit {
		return w, h
	}
	if w >= h {
		return limit, max(1, (h*limit+w/2)/w)
	}
	return max(1, (w*limit+h/2)/h), limit
}
