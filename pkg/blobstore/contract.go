// Copyright (c) 2026 Reliant Labs

// Package blobstore is object storage for files a browser uploads and
// downloads directly: the API hands out short-lived signed URLs, and the
// bytes never pass through the API process.
//
// The interface is narrow on purpose. A handler presigns an upload for a key
// it chose (PresignPut), the browser PUTs the file to that URL, and the
// handler later confirms what landed (Stat), hands out a download URL
// (PresignGet), lists a prefix or deletes. Store itself streams no bytes.
//
// # Reading and writing on the server
//
// Some bytes have no browser behind them: a server-side confirmation that
// sniffs and hashes what a presigned PUT stored, or a job that copies a file
// it already holds into the bucket. Every store here is an ObjectReader and
// an ObjectWriter for that. The package-level Open streams an object, or one
// byte range of it (OpenOptions), and PutObject streams a body into one,
// holding it to a declared length and a MaxBytes limit while it streams: a
// body that breaks either fails the call, and no object, partial or whole,
// is stored. Both refuse (ErrUnsupported) a Store that does not offer them.
//
// # Inline previews
//
// PresignGet serves an object with the Content-Type it was stored with,
// which is whatever the uploader declared. To preview an object inline, set
// GetOptions.ResponseContentType (and Inline): the URL then forces that type
// on the response, whatever was stored. Only the media types a browser
// renders without running anything are accepted (InlineSafe: PNG, JPEG, GIF,
// WebP, MP4 and WebM), so a forced type can never make the bucket's origin
// render HTML or SVG. Decide the type from the object's bytes (Open and
// sniff), not from what the uploader claimed.
//
// The main backend speaks the S3 API (NewS3, over minio-go), which covers
// MinIO in dev, AWS S3, Cloudflare R2, and Google Cloud Storage through its
// S3 interoperability with HMAC keys. NewGCS is Google Cloud Storage natively,
// with no HMAC key: it lists and stats through the JSON API under the
// process's own credentials and signs V4 URLs keylessly, through IAM signBlob
// as a service account. NewMemory is the in-process fake for unit tests.
//
// # Browsing and safe downloads
//
// Beside the flat List, every store here is a LevelLister: ListLevel lists
// one "/"-delimited level of the key space (objects and common prefixes) with
// an opaque continuation token, the shape a file browser pages through. And
// every store is a DownloadPresigner: PresignDownload signs a GET whose
// response is always an attachment of type application/octet-stream, so a
// stored HTML or SVG object can never render inline on the bucket's origin.
// The package-level ListLevel and PresignDownload take any Store and refuse
// (ErrUnsupported) one that does not offer them, rather than degrading to a
// weaker answer.
//
// Keys are validated (ValidateKey): no leading "/", no "." or ".." segments,
// no empty segments, no backslashes or control characters. A multi-tenant
// caller wraps the store in Scoped, which joins every key under a fixed
// prefix, so code holding the scoped store cannot name another tenant's
// object, whatever key it is handed. Privileged bucket readers may opt into
// S3Config.AllowOpaqueKeys or GCSConfig.AllowOpaqueKeys to read pre-existing
// provider names without normalizing them. That opt-in never changes upload,
// delete or Scoped validation; authorize the whole bucket before enabling it.
//
// # Bounding upload size
//
// A presigned PUT is signed with the object's exact Content-Length (and its
// Content-Type), so the storage service refuses a body of any other size or
// type: the caller states the size up front, checks it against its own limit
// (PutOptions.MaxBytes does that here), and the signature enforces it. The
// alternative, a presigned POST policy with content-length-range, is not
// portable: Cloudflare R2 does not implement POST Object at all. After the
// upload, Stat reports what actually landed; confirm it before recording it.
package blobstore

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// Store is object storage addressed by key. Methods validate keys before
// calling out; configured privileged bucket reads may accept opaque provider
// names, while writes and tenant-scoped access always require ValidateKey.
type Store interface {
	// PresignPut returns the request a client sends to upload key: a PUT of
	// exactly opts.ContentLength bytes of opts.ContentType. An existing
	// object at key is replaced by the upload.
	PresignPut(ctx context.Context, key string, opts PutOptions) (PresignedRequest, error)
	// PresignGet returns a GET request for key. It does not check that the
	// object exists; the URL answers 404 when it does not.
	PresignGet(ctx context.Context, key string, opts GetOptions) (PresignedRequest, error)
	// Stat reports the object at key, or ErrNotFound.
	Stat(ctx context.Context, key string) (Object, error)
	// Delete removes the object at key. Deleting a missing object is not an
	// error.
	Delete(ctx context.Context, key string) error
	// List returns one page of the objects whose keys start with prefix, in
	// key order. An empty prefix lists everything the store can see.
	List(ctx context.Context, prefix string, opts ListOptions) (ListPage, error)
}

// PutOptions describe the one upload a PresignPut URL admits.
type PutOptions struct {
	// ContentType is the upload's media type. Required: it is signed, so the
	// client must send exactly this Content-Type header.
	ContentType string
	// ContentLength is the upload's exact size in bytes. Required and > 0:
	// it is signed, so the storage service refuses a body of any other size.
	ContentLength int64
	// MaxBytes, when > 0, refuses to presign a ContentLength above it
	// (ErrTooLarge). The caller's own limit, checked before anything is
	// signed.
	MaxBytes int64
	// TTL is how long the URL stays valid. Zero means DefaultTTL; it must be
	// at most MaxTTL.
	TTL time.Duration
}

// GetOptions describe a PresignGet URL.
type GetOptions struct {
	// TTL is how long the URL stays valid. Zero means DefaultTTL; it must be
	// at most MaxTTL.
	TTL time.Duration
	// DownloadName, when set, makes the response a download
	// (Content-Disposition: attachment) saved under this file name. With
	// Inline it is the name the browser offers when the preview is saved.
	DownloadName string
	// ResponseContentType, when set, is the Content-Type the response
	// carries, overriding the type the object was stored with. It must be
	// one InlineSafe accepts (image/png, image/jpeg, image/gif, image/webp,
	// video/mp4, video/webm), with no parameters; any other is
	// ErrInvalidOptions.
	ResponseContentType string
	// Inline makes the response render in the browser
	// (Content-Disposition: inline) rather than download. It requires
	// ResponseContentType, so an inline response never carries a type the
	// uploader chose.
	Inline bool
}

// ListOptions page through List.
type ListOptions struct {
	// After lists only keys after this one: the previous page's Next.
	After string
	// Limit caps the page. Zero means MaxListLimit, and so does anything
	// above it.
	Limit int
}

// PresignedRequest is a request a client can send without credentials.
type PresignedRequest struct {
	// Method is the HTTP method: PUT for an upload, GET for a download.
	Method string
	// URL is the signed URL, valid until ExpiresAt.
	URL string
	// Headers are the headers the request must carry, exactly. For an upload
	// that is Content-Type. Content-Length is signed too, but a browser sets
	// it from the body and refuses to let a script set it; send a body of the
	// size that was presigned.
	Headers map[string]string
	// ExpiresAt is when the URL stops working.
	ExpiresAt time.Time
}

// Object is what a store reports about one stored object.
type Object struct {
	// Key is the object's key, as the caller of this store names it (a
	// Scoped store reports keys without its prefix).
	Key          string
	Size         int64
	ContentType  string
	ETag         string
	LastModified time.Time
	// SHA256 is the lowercase hex SHA-256 of the object's bytes, set only
	// where this process saw every byte: PutObject hashes the body as it
	// streams. Stat, List, ListLevel and Open leave it empty, because the
	// services do not all report one (GCS keeps only MD5 and CRC32C, and S3
	// only for uploads that sent a checksum). To hash an object a browser
	// uploaded, read it with Open.
	SHA256 string
}

// ListPage is one page of List.
type ListPage struct {
	Objects []Object
	// Next is the ListOptions.After that continues the listing; empty when
	// this page is the last.
	Next string
}

const (
	// DefaultTTL is the lifetime of a presigned URL whose options set none:
	// long enough to upload a large file on a slow link, short enough that a
	// leaked URL goes stale quickly.
	DefaultTTL = 15 * time.Minute
	// MaxTTL is the longest lifetime SigV4 allows a presigned URL.
	MaxTTL = 7 * 24 * time.Hour
	// MaxListLimit is the largest page List returns, S3's own maximum.
	MaxListLimit = 1000
)

// The errors a Store returns, classified for svcerr: a handler that passes
// one (or an error wrapping one) to svcerr.Wrap answers with the matching
// Connect code, and the client reads only the short detail below. The
// context a store wraps around them (the key, the vendor's message) reaches
// the log, never the client.
var (
	// ErrNotFound is Stat on a key that holds no object. It is an answer,
	// not a failure: the instrumentation logs it as an expected outcome.
	ErrNotFound = svcerr.NotFound("object")
	// ErrInvalidKey is a key (or prefix) ValidateKey refuses.
	ErrInvalidKey = svcerr.InvalidArgument("invalid object key")
	// ErrInvalidOptions is a PutOptions, GetOptions or ListOptions the store
	// cannot honour: a missing content type, a non-positive length, a TTL
	// past MaxTTL, a response type InlineSafe refuses. It is also a
	// PutObject body whose length is not the ContentLength it declared, and
	// an Open offset past the object's end.
	ErrInvalidOptions = svcerr.InvalidArgument("invalid storage request")
	// ErrTooLarge is a PutOptions.ContentLength above its MaxBytes, or a
	// PutObject body longer than its PutObjectOptions.MaxBytes.
	ErrTooLarge = svcerr.InvalidArgument("upload too large")
	// ErrInvalidPageToken is a LevelOptions.PageToken this store did not
	// issue for this listing: garbled, from another prefix, bucket or
	// backend, or refused by the service.
	ErrInvalidPageToken = svcerr.InvalidArgument("invalid page token")
	// ErrUnsupported is ListLevel, PresignDownload, Open or PutObject on a
	// Store that does not implement it (every store in this package does).
	ErrUnsupported = svcerr.Unimplemented("storage operation not supported by this store")
)

// LevelLister lists one level of a store's "/"-delimited key hierarchy.
// Every Store in this package implements it; use the package-level
// ListLevel to call it on a Store.
type LevelLister interface {
	// ListLevel returns one page of what lies directly under prefix: the
	// objects whose keys start with prefix and hold no further "/" after
	// it, and the common prefixes (each ending in "/") that group the
	// deeper keys, like the entries of a directory. It never recurses.
	ListLevel(ctx context.Context, prefix string, opts LevelOptions) (LevelPage, error)
}

// LevelOptions page through ListLevel.
type LevelOptions struct {
	// PageToken continues a listing: the previous page's Next, passed with
	// the same prefix to the same store. Empty starts at the beginning. A
	// token is opaque and bound to its store, bucket and prefix; any other
	// is ErrInvalidPageToken.
	PageToken string
	// Limit caps the entries (objects plus prefixes) of the page. Zero
	// means MaxListLimit, and so does anything above it.
	Limit int
}

// LevelPage is one page of ListLevel. Objects and Prefixes are each in key
// order; together they are the page's slice of one lexical listing.
type LevelPage struct {
	// Objects are the objects at this level. Object.ContentType is empty
	// when the backend's listing does not report it (S3's does not; Stat
	// does).
	Objects []Object
	// Prefixes are the common prefixes at this level, each the prefix
	// asked for plus one more segment and a trailing "/": list one with
	// ListLevel to descend.
	Prefixes []string
	// Next is the LevelOptions.PageToken that continues the listing; empty
	// when this page is the last. A page may hold fewer than Limit entries
	// (even none) and still have a Next.
	Next string
}

// ObjectAccess is the byte-level upload and download a client performs
// against a presigned URL. Only an in-process store such as Memory
// implements it: it performs the transfer directly, so a test can play the
// browser. (Server-side reads and writes, which every store offers, are
// ObjectReader and ObjectWriter.)
type ObjectAccess interface {
	// Put stores data at key, as a completed upload of a PresignPut URL
	// would.
	Put(key string, data []byte, contentType string) error
	// Get returns a copy of the bytes stored at key, as a download of a
	// PresignGet URL would, and whether there were any.
	Get(key string) ([]byte, bool)
}

// ObjectReader streams stored objects into the API process. Every Store in
// this package implements it; use the package-level Open to call it on a
// Store.
type ObjectReader interface {
	// Open streams the object at key, or the byte range opts names, and
	// reports the whole object: Object.Size is the object's size, not the
	// range's. The caller must close the reader. A key that holds no object
	// is ErrNotFound, reported by Open itself rather than by the first Read.
	//
	// The stream outlives the call: the instrumentation's span, metrics and
	// log record cover opening it, not reading it, and reading continues
	// on ctx. So ctx must stay live until the stream is read, and a custom
	// S3Config.Chain or GCSConfig.Chain whose middleware puts a timeout on
	// the call's context would cancel the stream when the call returns.
	Open(ctx context.Context, key string, opts OpenOptions) (io.ReadCloser, Object, error)
}

// OpenOptions select the bytes Open streams. The zero value streams the
// whole object.
type OpenOptions struct {
	// Offset is the first byte to stream. At the object's size the stream
	// is empty; past it is ErrInvalidOptions. Negative is ErrInvalidOptions.
	Offset int64
	// Length caps the bytes streamed. Zero streams to the end of the object,
	// and so does a range that runs past it. Negative is ErrInvalidOptions.
	// To sniff a type, Length 512 reads what http.DetectContentType looks at.
	Length int64
}

// ObjectWriter stores a body the API process holds, with no presigned URL
// and no browser. Every Store in this package implements it; use the
// package-level PutObject to call it on a Store.
type ObjectWriter interface {
	// PutObject stores body at key, replacing any object there, and reports
	// what it stored, including Object.SHA256, hashed as the body streamed.
	// LastModified is zero when the service does not report it on upload
	// (an S3 PUT does not; Stat does).
	//
	// The body ends where its Read returns io.EOF itself, as io.Copy reads
	// it; a Read error, even one wrapping io.EOF, fails the call with that
	// error. A body that is not exactly opts.ContentLength bytes (when set)
	// is ErrInvalidOptions, and one longer than opts.MaxBytes is ErrTooLarge.
	// Either is caught while the body streams, and the upload is abandoned
	// before the service commits it, so no object is stored and an object
	// already at key is left as it was. Any other failure leaves it as it
	// was too: a single PUT never commits a partial body, and a multipart
	// upload that fails is never completed. Aborting it is best effort,
	// though (a cancelled ctx or a failing service can leave its parts
	// behind, invisible but billed), so give an S3 bucket a lifecycle rule
	// that aborts incomplete multipart uploads (AbortIncompleteMultipartUpload,
	// after a day). GCS discards an abandoned resumable upload after a week.
	PutObject(ctx context.Context, key string, body io.Reader, opts PutObjectOptions) (Object, error)
}

// PutObjectOptions describe the body PutObject stores.
type PutObjectOptions struct {
	// ContentType is the object's media type. Required, as for PresignPut.
	ContentType string
	// ContentLength, when > 0, is the body's exact size: a body that ends
	// sooner or runs longer fails the call. Zero means the size is not
	// known up front and the body is read to its end. Negative is
	// ErrInvalidOptions.
	ContentLength int64
	// MaxBytes, when > 0, is the largest body admitted: a ContentLength
	// above it is refused before anything is sent, and a body of unknown
	// size that runs past it fails the call (ErrTooLarge).
	MaxBytes int64
}

// DownloadPresigner signs forced downloads. Every Store in this package
// implements it; use the package-level PresignDownload to call it on a Store.
type DownloadPresigner interface {
	// PresignDownload returns a GET request for key whose response is
	// Content-Type application/octet-stream with an attachment
	// Content-Disposition, whatever type the object was stored with. Like
	// PresignGet, it does not check that the object exists.
	PresignDownload(ctx context.Context, key string, opts DownloadOptions) (PresignedRequest, error)
}

// DownloadOptions describe a PresignDownload URL.
type DownloadOptions struct {
	// TTL is how long the URL stays valid. Zero means DefaultTTL; it must be
	// at most MaxTTL.
	TTL time.Duration
	// DownloadName is the file name the download is saved under. Empty
	// means the key's last segment.
	DownloadName string
}

// DownloadContentType is the response Content-Type PresignDownload forces:
// a type no browser renders, so the response can only be saved.
const DownloadContentType = "application/octet-stream"

// ListLevel lists one level of store under prefix (LevelLister.ListLevel).
// A store that does not implement LevelLister is ErrUnsupported: it is never
// emulated with a flat List, which would read every key below the level.
func ListLevel(ctx context.Context, store Store, prefix string, opts LevelOptions) (LevelPage, error) {
	l, ok := store.(LevelLister)
	if !ok {
		return LevelPage{}, errorf(ErrUnsupported, "%T does not implement ListLevel", store)
	}
	return l.ListLevel(ctx, prefix, opts)
}

// PresignDownload signs a forced download of key from store
// (DownloadPresigner.PresignDownload). A store that does not implement
// DownloadPresigner is ErrUnsupported: it never falls back to PresignGet,
// whose response carries the stored type.
func PresignDownload(ctx context.Context, store Store, key string, opts DownloadOptions) (PresignedRequest, error) {
	d, ok := store.(DownloadPresigner)
	if !ok {
		return PresignedRequest{}, errorf(ErrUnsupported, "%T does not implement PresignDownload", store)
	}
	return d.PresignDownload(ctx, key, opts)
}

// errorf wraps sentinel with operator context.
func errorf(sentinel error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", sentinel, fmt.Sprintf(format, args...))
}
