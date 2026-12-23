package pdfdoc

import (
	"bytes"
	"compress/zlib"
	"testing"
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
		if _, ok := repairTrailer(z.Bytes(), limit); ok != tc.want {
			t.Errorf("repairTrailer(%d bytes, limit %d) ok = %v, want %v", tc.size, limit, ok, tc.want)
		}
	}
}
