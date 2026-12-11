package hpc

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestS3Live runs against a real endpoint when HPC_S3_LIVE=1 and the AWS_*
// variables are set: it makes carrel-s3-check, writes, reads through a
// presigned URL, lists and removes it all again.
func TestS3Live(t *testing.T) {
	if os.Getenv("HPC_S3_LIVE") != "1" {
		t.Skip("HPC_S3_LIVE is not 1")
	}
	c := &S3{Endpoint: os.Getenv("AWS_ENDPOINT_URL"), Region: os.Getenv("AWS_REGION"), KeyID: os.Getenv("AWS_ACCESS_KEY_ID"), Secret: os.Getenv("AWS_SECRET_ACCESS_KEY")}
	ctx := context.Background()
	b := "carrel-s3-check"
	if err := c.EnsureBucket(ctx, b); err != nil {
		t.Fatal(err)
	}
	defer func() {
		r, err := c.do(ctx, http.MethodDelete, b, "", nil, nil, 0)
		if err != nil || r.StatusCode/100 != 2 {
			t.Errorf("delete bucket: %v %v", r, err)
		}
	}()
	if err := c.EnsureBucket(ctx, b); err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if err := c.Put(ctx, b, "a dir/x+y.txt", strings.NewReader("hello"), 5); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(c.Presign(http.MethodGet, b, "a dir/x+y.txt", time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello" {
		t.Fatalf("presigned get: %d %q", resp.StatusCode, body)
	}
	req, _ := http.NewRequest(http.MethodPut, c.Presign(http.MethodPut, b, "up.bin", time.Minute), strings.NewReader("12345678"))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("presigned put: %v %v", resp, err)
	}
	objs, _, err := c.List(ctx, b, "", 0)
	if err != nil || len(objs) != 2 {
		t.Fatalf("list: %v %v", objs, err)
	}
	if n, err := c.Size(ctx, b); err != nil || n != 13 {
		t.Fatalf("size: %d %v", n, err)
	}
	for _, o := range objs {
		if err := c.Delete(ctx, b, o.Key); err != nil {
			t.Fatal(err)
		}
	}
}
