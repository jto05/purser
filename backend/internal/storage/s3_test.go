// Integration test for Store against an S3-compatible server. Skipped
// unless TEST_S3_ENDPOINT is set (the docker-compose.local.yml stack
// provides one); credentials come from AWS_ACCESS_KEY_ID /
// AWS_SECRET_ACCESS_KEY as usual.

package storage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// TestStoreRoundTrip uploads an object, downloads it through a presigned
// URL the way a browser would (checking the filename header), and deletes
// it.
func TestStoreRoundTrip(t *testing.T) {
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("TEST_S3_ENDPOINT not set; skipping S3 integration test")
	}
	ctx := context.Background()
	bucket := "transitlog-test"

	st, err := NewStore(ctx, Options{Region: "us-east-1", Bucket: bucket, Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	var owned *types.BucketAlreadyOwnedByYou
	var exists *types.BucketAlreadyExists
	if err != nil && !errors.As(err, &owned) && !errors.As(err, &exists) {
		t.Fatalf("create bucket: %v", err)
	}

	key := DocumentKey("00000000-0000-0000-0000-000000000001")
	const body = "%PDF-1.4 test"
	if err := st.Upload(ctx, key, "application/pdf", strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}

	url, err := st.PresignedDownloadURL(ctx, key, "Packing list №1.pdf", 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, endpoint+"/"+bucket+"/") {
		t.Errorf("presigned URL should be path-style on %s: %s", endpoint, url)
	}
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(got) != body {
		t.Fatalf("download: status %d, body %q", resp.StatusCode, got)
	}
	// The key is a UUID, so the browser's filename comes from this header.
	if cd := resp.Header.Get("Content-Disposition"); cd != `inline; filename*=utf-8''Packing%20list%20%E2%84%961.pdf` {
		t.Errorf("Content-Disposition = %q", cd)
	}

	// A tampered signature must be refused, proving auth is enforced.
	bad, _ := http.Get(url + "0")
	if bad != nil {
		bad.Body.Close()
		if bad.StatusCode == http.StatusOK {
			t.Error("tampered presigned URL was accepted")
		}
	}

	// Inside Docker the API reaches S3 at one address and browsers at
	// another. Upload through Endpoint, sign for PublicEndpoint, and the
	// browser-side download must still verify.
	if internal := strings.Replace(endpoint, "localhost", "127.0.0.1", 1); internal != endpoint {
		split, err := NewStore(ctx, Options{Region: "us-east-1", Bucket: bucket, Endpoint: internal, PublicEndpoint: endpoint})
		if err != nil {
			t.Fatal(err)
		}
		if err := split.Upload(ctx, key, "application/pdf", strings.NewReader(body)); err != nil {
			t.Fatal(err)
		}
		url, err := split.PresignedDownloadURL(ctx, key, "a.pdf", 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(url, endpoint+"/") {
			t.Errorf("presigned URL should use the public endpoint %s: %s", endpoint, url)
		}
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("download via public endpoint: status %d", resp.StatusCode)
		}
	}

	if err := st.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
}
