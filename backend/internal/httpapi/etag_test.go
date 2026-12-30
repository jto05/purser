// Unit tests for reading ETags back from If-Match. No database needed.

package httpapi

import (
	"net/http/httptest"
	"testing"
	"time"
)

// TestParseIfMatch checks that an ETag is accepted as sent and as Caddy
// rewrites it, and that anything else is an error.
func TestParseIfMatch(t *testing.T) {
	want := time.UnixMicro(1798588659874778)
	for _, tc := range []struct {
		header string
		ok     bool
	}{
		{etag(want), true},
		{`"1798588659874778-gzip"`, true},
		{`"1798588659874778-zstd"`, true},
		{`W/"1798588659874778"`, true},
		{`"-gzip"`, false},
		{`"abc"`, false},
		{`*`, false},
	} {
		r := httptest.NewRequest("PUT", "/", nil)
		r.Header.Set("If-Match", tc.header)
		got, err := parseIfMatch(r)
		if (err == nil) != tc.ok {
			t.Errorf("parseIfMatch(%s) error = %v, want ok = %v", tc.header, err, tc.ok)
			continue
		}
		if tc.ok && !got.Equal(want) {
			t.Errorf("parseIfMatch(%s) = %v, want %v", tc.header, got, want)
		}
	}
}
