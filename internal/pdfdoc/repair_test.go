package pdfdoc

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dobbo-ca/byblos/internal/limits"
)

// A predictor can make the inflated layer up to twice the decoded stream limit,
// so that is where repairTrailer stops.
func TestRepairTrailerAppliesTheStreamLimit(t *testing.T) {
	const limit = 1 << 10
	for _, tc := range []struct {
		size int
		want bool
	}{
		{2 * limit, true},
		{2*limit + 1, false},
		{1 << 20, false},
	} {
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		if _, err := zw.Write(make([]byte, tc.size)); err != nil {
			t.Fatalf("deflate: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("deflate close: %v", err)
		}
		if _, _, ok := repairTrailer(z.Bytes(), limit); ok != tc.want {
			t.Errorf("repairTrailer(%d bytes, limit %d) ok = %v, want %v", tc.size, limit, ok, tc.want)
		}
	}
}

// Bytes inflated while recovering a damaged stream count toward the page's total,
// once per /Contents reference, whether or not the stream is recovered.
func TestRecoveredStreamsCountTowardThePageLimit(t *testing.T) {
	const size = 1000
	deflate := func(flushOnly bool) []byte {
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		if _, err := zw.Write(make([]byte, size)); err != nil {
			t.Fatalf("deflate: %v", err)
		}
		end := zw.Close
		if flushOnly {
			end = zw.Flush
		}
		if err := end(); err != nil {
			t.Fatalf("deflate end: %v", err)
		}
		return z.Bytes()
	}
	badChecksum := deflate(false)
	badChecksum[len(badChecksum)-1] ^= 0xFF
	// 0x07 is a reserved deflate block type.
	badData := append(deflate(true), 0x07)
	// Eight runs of 128 bytes, then a literal run with its bytes missing.
	badRuns := append(bytes.Repeat([]byte{0x81, 'a'}, 8), 0x05)

	lim := limits.Limits{MaxStreamBytes: 4 * size, MaxPageStreamBytes: 4 * size}
	page := func(filter string, data []byte, refs int) (*Page, error) {
		pdf := limitsPDF([]string{
			"<< /Type /Catalog /Pages 2 0 R >>",
			"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Contents [" + strings.Repeat("4 0 R ", refs) + "] >>",
			fmt.Sprintf("<< /Filter /%s /Length %d >>\nstream\n%s\nendstream", filter, len(data), data),
		})
		d, err := OpenLimits(context.Background(), bytes.NewReader(pdf), lim)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		return d.Page(1)
	}

	p, err := page("FlateDecode", badChecksum, 3)
	if err != nil {
		t.Fatalf("under the limit: %v", err)
	}
	if len(p.Content) != 3*size || !p.ContentRecovered {
		t.Errorf("under the limit: %d bytes, recovered %v; want %d, true", len(p.Content), p.ContentRecovered, 3*size)
	}

	for _, tc := range []struct {
		name, filter string
		data         []byte
	}{
		{"recovered", "FlateDecode", badChecksum},
		{"not recovered", "FlateDecode", badData},
		{"other filter", "RunLengthDecode", badRuns},
	} {
		_, err := page(tc.filter, tc.data, 6)
		var le *limits.LimitError
		if !errors.As(err, &le) || le.Name != "page-stream-bytes" {
			t.Errorf("%s: err = %v; want *LimitError page-stream-bytes", tc.name, err)
		}
	}
}
