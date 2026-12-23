package pdfdoc

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"

	"github.com/dobbo-ca/byblos/internal/limits"
	"github.com/dobbo-ca/pdf-go/pkg/filter"
	"github.com/dobbo-ca/pdf-go/pkg/pdfcpu/types"
)

func repairStream(entries string, data []byte) string {
	return fmt.Sprintf("<< %s /Length %d >>\nstream\n%s\nendstream", entries, len(data), data)
}

// repairDoc opens a one-page document whose /Contents lists the given streams,
// objects 4 and up. resources is the page's /Resources body.
func repairDoc(t *testing.T, lim limits.Limits, resources string, streams []string, more ...string) *doc {
	t.Helper()
	var refs strings.Builder
	for i := range streams {
		fmt.Fprintf(&refs, "%d 0 R ", 4+i)
	}
	bodies := append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << " + resources + " >> /Contents [" + refs.String() + "] >>",
	}, streams...)
	d, err := OpenLimits(context.Background(), bytes.NewReader(limitsPDF(append(bodies, more...))), lim)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return d.(*doc)
}

// partialRuns is RunLength data that yields 128*n bytes, then ends inside a run.
func partialRuns(n int) []byte {
	return append(bytes.Repeat([]byte{0x81, 'a'}, n), 0x05)
}

// partialLZW is LZW data that yields all of data, then an unassigned code.
func partialLZW(t *testing.T, data []byte) []byte {
	t.Helper()
	f, err := filter.NewFilter(filter.LZW, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := f.Encode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	z, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	// The last code is the end marker; ones there and after it are unassigned.
	return append(z[:len(z)-2], 0xFF, 0xFF, 0xFF, 0xFF)
}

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
// whether or not the stream is recovered.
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
	badRuns := partialRuns(9)

	lim := limits.Limits{MaxStreamBytes: 4 * size, MaxPageStreamBytes: 4 * size}
	page := func(filter string, data []byte, elements int) (*Page, error) {
		var streams []string
		for range elements {
			streams = append(streams, repairStream("/Filter /"+filter, data))
		}
		return repairDoc(t, lim, "", streams).Page(1)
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

// A layer that fails is charged by what it produced, whatever its input size
// or parameters.
func TestFailedLayerIsChargedWhatItProduced(t *testing.T) {
	const wide = 1 << 20
	noise := make([]byte, 8<<10)
	rand.New(rand.NewSource(1)).Read(noise)
	for _, tc := range []struct {
		name, filter string
		parms        types.Dict
		data         []byte
		produced     int64
	}{
		{"run length", filter.RunLength, nil, partialRuns(40), 40 * 128},
		{"LZW", filter.LZW, nil, partialLZW(t, noise), int64(len(noise))},
		{"nothing produced", filter.ASCII85, nil, []byte("no end marker"), 0},
		// Each 1 bit repeats the white row above it; a run of zeros is no code.
		{"CCITT", filter.CCITTFax, types.Dict{
			"K": types.Integer(-1), "Columns": types.Integer(wide), "Rows": types.Integer(100),
		}, append([]byte{0xFF}, make([]byte, 8)...), 8 * wide / 8},
	} {
		d := &doc{}
		sd := types.StreamDict{
			Dict:           types.NewDict(),
			Raw:            tc.data,
			FilterPipeline: []types.PDFFilter{{Name: tc.filter, DecodeParms: tc.parms}},
		}
		if _, ok, err := d.decodeRecovering(sd); ok || err != nil {
			t.Errorf("%s: ok = %v, err = %v; want a drop", tc.name, ok, err)
		}
		if d.pageBytes > tc.produced || 2*d.pageBytes < tc.produced {
			t.Errorf("%s: charged %d bytes; want at most the %d produced, and at least half", tc.name, d.pageBytes, tc.produced)
		}
	}
}

// Damaged elements that decode to little leave a healthy sibling readable.
func TestDamagedElementsKeepAHealthySibling(t *testing.T) {
	noise := make([]byte, 16<<10)
	rand.New(rand.NewSource(1)).Read(noise)
	bad := repairStream("/Filter /LZWDecode", partialLZW(t, noise))
	const healthy = "0 0 10 10 re f"
	p, err := repairDoc(t, limits.Limits{}, "", []string{bad, bad, repairStream("", []byte(healthy))}).Page(1)
	if err != nil {
		t.Fatal(err)
	}
	if string(p.Content) != healthy || !p.ContentRecovered {
		t.Errorf("content = %q, recovered %v; want %q, true", p.Content, p.ContentRecovered, healthy)
	}
}

// A form that does not decode is charged once for the page, and is not decoded
// again by a later Do.
func TestUndecodableFormIsChargedOnce(t *testing.T) {
	const produced, charged = 9 * 128, 1024
	form := repairStream("/Type /XObject /Subtype /Form /BBox [0 0 1 1] /Filter /RunLengthDecode", partialRuns(9))
	d := repairDoc(t, limits.Limits{MaxStreamBytes: 2 * produced, MaxPageStreamBytes: 2 * produced},
		"/XObject << /A 5 0 R /B 6 0 R /C 7 0 R >>",
		[]string{repairStream("", nil)}, form, form, form)
	p, err := d.Page(1)
	if err != nil {
		t.Fatal(err)
	}
	do := func(name string, want int64) {
		t.Helper()
		if _, ok := d.XObject(p.Scope, name); ok {
			t.Errorf("form %s resolved; want it refused", name)
		}
		if d.pageBytes != want {
			t.Errorf("after %s: %d bytes charged, want %d", name, d.pageBytes, want)
		}
	}
	do("A", charged)
	do("A", charged)
	if len(d.failed) != 1 {
		t.Errorf("%d failures remembered, want 1", len(d.failed))
	}
	do("B", 2*charged)
	if err := d.Err(); err != nil {
		t.Errorf("within the limit: Err() = %v", err)
	}
	do("C", 2*produced)
	var le *limits.LimitError
	if !errors.As(d.Err(), &le) || le.Name != "page-stream-bytes" {
		t.Errorf("past the limit: Err() = %v; want *LimitError page-stream-bytes", d.Err())
	}
}
