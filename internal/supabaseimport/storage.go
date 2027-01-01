package supabaseimport

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/pkg/blobstore"
)

// hostedBucketNameMax is forge.Bucket's name limit on forge.OnHosted: the
// platform prefixes it to make the cloud bucket's name.
const hostedBucketNameMax = 40

// BucketPlan is one Supabase bucket and the forge.Bucket it becomes.
type BucketPlan struct {
	// Source is the Supabase bucket id.
	Source string `json:"source"`
	// Name is the forge.Bucket name: S3's rule, at most 40 characters.
	Name       string `json:"name"`
	PublicRead bool   `json:"public_read"`
	Objects    int    `json:"objects"`
	Bytes      int64  `json:"bytes"`
	// Limits are Supabase's per-bucket upload limits, which forge enforces in
	// the presigning handler instead (blobstore.PutOptions.MaxBytes, a
	// content-type check).
	FileSizeLimit    *int64   `json:"file_size_limit,omitempty"`
	AllowedMimeTypes []string `json:"allowed_mime_types,omitempty"`
	// BadKeys are object names forge/pkg/blobstore refuses as keys.
	BadKeys []string `json:"bad_keys,omitempty"`
}

var nonBucketChars = regexp.MustCompile(`[^a-z0-9-]+`)

// PlanBuckets maps every bucket to a valid, unique forge.Bucket name and
// tallies its objects.
func PlanBuckets(buckets []Bucket, objects []Object) []BucketPlan {
	used := map[string]bool{}
	out := make([]BucketPlan, 0, len(buckets))
	idx := map[string]int{}
	for _, b := range buckets {
		name := bucketName(b.ID)
		base := name
		for n := 2; used[name]; n++ {
			suffix := fmt.Sprintf("-%d", n)
			name = strings.TrimRight(base[:min(len(base), hostedBucketNameMax-len(suffix))], "-") + suffix
		}
		used[name] = true
		idx[b.ID] = len(out)
		out = append(out, BucketPlan{
			Source: b.ID, Name: name, PublicRead: b.Public,
			FileSizeLimit: b.FileSizeLimit, AllowedMimeTypes: b.AllowedMimeTypes,
		})
	}
	for _, o := range objects {
		i, ok := idx[o.Bucket]
		if !ok {
			continue
		}
		out[i].Objects++
		out[i].Bytes += o.Size
		if blobstore.ValidateKey(o.Name) != nil {
			out[i].BadKeys = append(out[i].BadKeys, o.Name)
		}
	}
	return out
}

// bucketName turns a Supabase bucket id ("Private Docs", "user_docs") into
// S3's rule: 3..40 lowercase letters, digits and hyphens.
func bucketName(id string) string {
	n := nonBucketChars.ReplaceAllString(strings.ToLower(id), "-")
	n = strings.Trim(n, "-")
	if len(n) > hostedBucketNameMax {
		n = strings.TrimRight(n[:hostedBucketNameMax], "-")
	}
	for len(n) < 3 {
		n = strings.Trim("bucket-"+n, "-")
		if len(n) < 3 {
			n += "-x"
		}
	}
	return n
}

// BucketsKCL is the forge.Bucket declarations, for an env's main.k.
func BucketsKCL(plans []BucketPlan) string {
	var b strings.Builder
	b.WriteString("buckets = [\n")
	for _, p := range plans {
		fmt.Fprintf(&b, "    forge.Bucket {name = %q", p.Name)
		if p.PublicRead {
			b.WriteString(", public_read = True")
		}
		b.WriteString(", runtime = forge.OnHosted {}}  # Supabase bucket " + fmt.Sprintf("%q", p.Source) + "\n")
	}
	b.WriteString("]\n")
	return b.String()
}

// ObjectURL is the Storage API URL that serves an object to the service role.
func ObjectURL(apiURL, bucket, name string) string {
	segs := strings.Split(name, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.TrimRight(apiURL, "/") + "/storage/v1/object/" + url.PathEscape(bucket) + "/" + strings.Join(segs, "/")
}

// DownloadObject copies one object's bytes from the Storage API into dst.
// The service-role key reads every bucket, private ones included.
func DownloadObject(ctx context.Context, client *http.Client, apiURL, serviceKey, bucket, name string, dst io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ObjectURL(apiURL, bucket, name), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+serviceKey)
	req.Header.Set("apikey", serviceKey)
	// Clone rather than mutate the caller's client: neither credential may
	// follow redirects, including apikey which net/http does not strip.
	confined := *client
	confined.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := confined.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return 0, fmt.Errorf("GET %s/%s: %s: %s", bucket, name, resp.Status, strings.TrimSpace(string(body)))
	}
	return io.Copy(dst, resp.Body)
}
