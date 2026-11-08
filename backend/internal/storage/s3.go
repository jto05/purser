// Package storage keeps uploaded documents (PDFs) in Amazon S3.
package storage

import (
	"context"
	"fmt"
	"io"
	"mime"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Store wraps S3 access for uploaded documents. Uploads are proxied
// through the backend (validated here, not trusted from the client); only
// downloads use presigned URLs so bytes flow browser<->S3 directly.
type Store struct {
	client    *s3.Client
	presigner *s3.PresignClient
	bucket    string
}

// Options configures a Store. Endpoint and PublicEndpoint are only for
// S3-compatible servers used in local, production-like runs; leave both
// empty on AWS.
type Options struct {
	Region string
	Bucket string
	// Endpoint is where the API reaches the S3-compatible server (for
	// example http://s3:8333 inside Docker). Setting it switches to
	// path-style URLs, which those servers need.
	Endpoint string
	// PublicEndpoint is the address browsers use for presigned download
	// URLs (for example http://localhost:8333). Defaults to Endpoint.
	PublicEndpoint string
}

// NewStore creates a Store from opts, using the default AWS credential
// chain (environment variables, shared config, or the instance role).
func NewStore(ctx context.Context, opts Options) (*Store, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(opts.Region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}

	client := s3.NewFromConfig(cfg, withEndpoint(opts.Endpoint))
	// Presigned URLs embed the host they are signed for, so they must be
	// signed for the address the browser will use, not the one inside the
	// Docker network.
	public := opts.PublicEndpoint
	if public == "" {
		public = opts.Endpoint
	}
	presignClient := client
	if public != opts.Endpoint {
		presignClient = s3.NewFromConfig(cfg, withEndpoint(public))
	}
	return &Store{
		client:    client,
		presigner: s3.NewPresignClient(presignClient),
		bucket:    opts.Bucket,
	}, nil
}

// withEndpoint points an S3 client at a custom endpoint, or leaves it on
// AWS when endpoint is empty. Custom endpoints get path-style addressing,
// and only send or check checksums when an operation requires it: S3-
// compatible servers often reject the default checksum parameters the SDK
// adds (such as X-Amz-Checksum-Mode on presigned URLs).
func withEndpoint(endpoint string) func(*s3.Options) {
	return func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	}
}

// DocumentKey returns the S3 object key for a document. It holds only the
// document's UUID: the original filename is kept in Postgres, never in the
// key. Documents aren't nested under a shipment, because one BoL covers
// several containers.
func DocumentKey(documentID string) string {
	return fmt.Sprintf("documents/%s.pdf", documentID)
}

// Upload writes body to S3 under key with the given Content-Type, replacing
// any existing object.
func (s *Store) Upload(ctx context.Context, key, contentType string, body io.Reader) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return fmt.Errorf("upload %s: %w", key, err)
	}
	return nil
}

// Delete removes the object at key. Like S3 itself, it does not treat a
// missing key as an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// PresignedDownloadURL returns a short-TTL GET URL for direct browser
// download. S3 serves the file inline (so a PDF opens in the browser) under
// filename, since the key itself is just a UUID.
func (s *Store) PresignedDownloadURL(ctx context.Context, key, filename string, ttl time.Duration) (string, error) {
	req, err := s.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
		// FormatMediaType quotes the name, and switches to RFC 2231
		// encoding (filename*=utf-8''...) for non-ASCII names.
		ResponseContentDisposition: aws.String(mime.FormatMediaType("inline", map[string]string{"filename": filename})),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("presign %s: %w", key, err)
	}
	return req.URL, nil
}
