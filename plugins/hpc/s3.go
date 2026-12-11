package hpc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// S3 is a small S3 client for one endpoint: path-style addressing and
// Signature Version 4, which SeaweedFS, MinIO and AWS all take. It signs
// every request itself; the key never leaves this process, so the HPC sees
// only presigned URLs or bytes the plugin relays.
type S3 struct {
	Endpoint string // https://s3.example.org, no path
	Region   string
	KeyID    string
	Secret   string
	Client   *http.Client
	// now is the clock requests are signed by; tests set it.
	now func() time.Time
}

const unsignedPayload = "UNSIGNED-PAYLOAD"

// S3Object is one object of a listing.
type S3Object struct {
	Key  string `json:"key"`
	Size int64  `json:"size"`
}

func (c *S3) clock() time.Time {
	if c.now != nil {
		return c.now().UTC()
	}
	return time.Now().UTC()
}

func (c *S3) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return http.DefaultClient
}

// objectURL is the path-style URL of a key in bucket; an empty key names
// the bucket.
func (c *S3) objectURL(bucket, key string) *url.URL {
	u, _ := url.Parse(strings.TrimRight(c.Endpoint, "/"))
	u.Path = "/" + bucket
	if key != "" {
		u.Path += "/" + key
	}
	u.RawPath = "/" + bucket
	if key != "" {
		u.RawPath += "/" + escapePath(key)
	}
	return u
}

// escapePath escapes each segment of a key as SigV4 wants: every byte but
// unreserved ones, keeping the slashes.
func escapePath(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = escape(p)
	}
	return strings.Join(parts, "/")
}

func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, escape(k)+"="+escape(v))
		}
	}
	return strings.Join(parts, "&")
}

func hmacSHA(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func sha(data string) string {
	s := sha256.Sum256([]byte(data))
	return hex.EncodeToString(s[:])
}

func (c *S3) signature(stamp, day, canonical string) (scope, sig string) {
	scope = day + "/" + c.Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + sha(canonical)
	k := hmacSHA([]byte("AWS4"+c.Secret), day)
	k = hmacSHA(k, c.Region)
	k = hmacSHA(k, "s3")
	k = hmacSHA(k, "aws4_request")
	return scope, hex.EncodeToString(hmacSHA(k, toSign))
}

// Presign returns a URL that allows method on key for expires, with no
// other credential: the member's agent and an HPC job use these.
func (c *S3) Presign(method, bucket, key string, expires time.Duration) string {
	t := c.clock()
	stamp, day := t.Format("20060102T150405Z"), t.Format("20060102")
	u := c.objectURL(bucket, key)
	q := url.Values{}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", c.KeyID+"/"+day+"/"+c.Region+"/s3/aws4_request")
	q.Set("X-Amz-Date", stamp)
	q.Set("X-Amz-Expires", strconv.Itoa(int(expires.Seconds())))
	q.Set("X-Amz-SignedHeaders", "host")
	canonical := method + "\n" + u.EscapedPath() + "\n" + canonicalQuery(q) + "\nhost:" + u.Host + "\n\nhost\n" + unsignedPayload
	_, sig := c.signature(stamp, day, canonical)
	u.RawQuery = canonicalQuery(q) + "&X-Amz-Signature=" + sig
	return u.String()
}

// do signs and sends one request. body may be nil; size is its length.
func (c *S3) do(ctx context.Context, method, bucket, key string, q url.Values, body io.Reader, size int64) (*http.Response, error) {
	u := c.objectURL(bucket, key)
	if q == nil {
		q = url.Values{}
	}
	u.RawQuery = canonicalQuery(q)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	t := c.clock()
	stamp, day := t.Format("20060102T150405Z"), t.Format("20060102")
	req.Header.Set("x-amz-date", stamp)
	req.Header.Set("x-amz-content-sha256", unsignedPayload)
	signed := "host;x-amz-content-sha256;x-amz-date"
	canonical := method + "\n" + u.EscapedPath() + "\n" + u.RawQuery + "\nhost:" + u.Host +
		"\nx-amz-content-sha256:" + unsignedPayload + "\nx-amz-date:" + stamp + "\n\n" + signed + "\n" + unsignedPayload
	scope, sig := c.signature(stamp, day, canonical)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.KeyID+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
	return c.client().Do(req)
}

// S3Error is a refused request: the status and the service's code.
type S3Error struct {
	Status int
	Code   string
}

func (e *S3Error) Error() string { return fmt.Sprintf("s3: %d %s", e.Status, e.Code) }

func s3Fail(r *http.Response) error {
	defer r.Body.Close()
	var body struct {
		Code string `xml:"Code"`
	}
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	_ = xml.Unmarshal(raw, &body)
	return &S3Error{Status: r.StatusCode, Code: body.Code}
}

// NotFound says err is a missing bucket or key.
func NotFound(err error) bool {
	var e *S3Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// EnsureBucket makes bucket unless it is there already.
func (c *S3) EnsureBucket(ctx context.Context, bucket string) error {
	r, err := c.do(ctx, http.MethodHead, bucket, "", nil, nil, 0)
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode == http.StatusOK {
		return nil
	}
	r, err = c.do(ctx, http.MethodPut, bucket, "", nil, nil, 0)
	if err != nil {
		return err
	}
	if r.StatusCode/100 != 2 {
		e := s3Fail(r)
		if se := (*S3Error)(nil); errors.As(e, &se) && (se.Code == "BucketAlreadyOwnedByYou") {
			return nil
		}
		return e
	}
	r.Body.Close()
	return nil
}

// Put stores size bytes of body under key.
func (c *S3) Put(ctx context.Context, bucket, key string, body io.Reader, size int64) error {
	if size == 0 {
		body = http.NoBody
	}
	r, err := c.do(ctx, http.MethodPut, bucket, key, nil, body, size)
	if err != nil {
		return err
	}
	if r.StatusCode/100 != 2 {
		return s3Fail(r)
	}
	r.Body.Close()
	return nil
}

// Get opens key; the caller closes it.
func (c *S3) Get(ctx context.Context, bucket, key string) (io.ReadCloser, int64, error) {
	r, err := c.do(ctx, http.MethodGet, bucket, key, nil, nil, 0)
	if err != nil {
		return nil, 0, err
	}
	if r.StatusCode != http.StatusOK {
		return nil, 0, s3Fail(r)
	}
	return r.Body, r.ContentLength, nil
}

// Delete removes key; a missing key is fine.
func (c *S3) Delete(ctx context.Context, bucket, key string) error {
	r, err := c.do(ctx, http.MethodDelete, bucket, key, nil, nil, 0)
	if err != nil {
		return err
	}
	if r.StatusCode/100 != 2 && r.StatusCode != http.StatusNotFound {
		return s3Fail(r)
	}
	r.Body.Close()
	return nil
}

// DeleteBucket removes an empty bucket; a missing one is fine.
func (c *S3) DeleteBucket(ctx context.Context, bucket string) error {
	return c.Delete(ctx, bucket, "")
}

// List returns every object under prefix, at most limit of them (0: no
// limit), and whether more were left out.
func (c *S3) List(ctx context.Context, bucket, prefix string, limit int) ([]S3Object, bool, error) {
	out := []S3Object{}
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "max-keys": {"1000"}}
		if prefix != "" {
			q.Set("prefix", prefix)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		r, err := c.do(ctx, http.MethodGet, bucket, "", q, nil, 0)
		if err != nil {
			return nil, false, err
		}
		if r.StatusCode != http.StatusOK {
			return nil, false, s3Fail(r)
		}
		var page struct {
			Contents []struct {
				Key  string `xml:"Key"`
				Size int64  `xml:"Size"`
			} `xml:"Contents"`
			Truncated bool   `xml:"IsTruncated"`
			Next      string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(r.Body).Decode(&page)
		r.Body.Close()
		if err != nil {
			return nil, false, err
		}
		for _, o := range page.Contents {
			if limit > 0 && len(out) == limit {
				return out, true, nil
			}
			out = append(out, S3Object{Key: o.Key, Size: o.Size})
		}
		if !page.Truncated || page.Next == "" {
			return out, false, nil
		}
		token = page.Next
	}
}

// Size is the bytes every object of bucket holds; a missing bucket holds 0.
func (c *S3) Size(ctx context.Context, bucket string) (int64, error) {
	objs, _, err := c.List(ctx, bucket, "", 0)
	if NotFound(err) {
		return 0, nil
	}
	var n int64
	for _, o := range objs {
		n += o.Size
	}
	return n, err
}
