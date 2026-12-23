package byblos

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dobbo-ca/byblos/internal/corpus"
)

// --- the corpus counts -------------------------------------------------------

// TestCorpusReadableCountIsWhatTheCorpusDeclares measures the readable count
// rather than trusting it. internal/corpus cannot do this itself: "readable"
// means a PDF reader opens it, and internal/corpus deliberately holds no PDF
// parser, so the measurement belongs in the package that has one.
//
// It asserts the identity of the unreadable document, not just how many there
// are. "malformed" is a truncation, and a second document that silently stopped
// parsing would otherwise be absorbed by a compensating edit to ReadableCount.
func TestCorpusReadableCountIsWhatTheCorpusDeclares(t *testing.T) {
	var unreadable []string
	for _, d := range corpus.All() {
		if _, err := Inspect(bytes.NewReader(d.Data)); err != nil {
			unreadable = append(unreadable, d.Name)
		}
	}
	readable := len(corpus.All()) - len(unreadable)
	if readable != corpus.ReadableCount {
		t.Errorf("%d of the %d documents in the corpus open; corpus.ReadableCount says %d "+
			"(unreadable: %v)", readable, len(corpus.All()), corpus.ReadableCount, unreadable)
	}
	if want := []string{"malformed"}; !slices.Equal(unreadable, want) {
		t.Errorf("the documents that do not open are %v; the corpus carries exactly one "+
			"deliberately broken document, %v. A document that stopped parsing by accident "+
			"is a regression, not a new ReadableCount.", unreadable, want)
	}
}

// corpusCountClaims is the set of phrasings a corpus figure has to be written
// in, and what each one must equal.
//
// This is a convention, and the honest cost of it is that a figure written some
// other way is invisible here. That is a deliberate trade: the alternative --
// hunting for any number that happens to sit near the word "corpus" -- flags
// every unrelated measurement in the tree and gets deleted the first time it
// does. Two fixed phrasings that everything in the tree already uses cost one
// rewording per claim and cannot false-positive.
//
// The patterns are disjoint by construction: "readable" between the digits and
// "corpus documents" is what tells the two apart, so a claim matches exactly
// one row.
var corpusCountClaims = []struct {
	re   *regexp.Regexp
	want func() int
	what string
}{
	{regexp.MustCompile(`(\d+) corpus documents`), func() int { return corpus.Count },
		"documents in the corpus (corpus.Count)"},
	{regexp.MustCompile(`(\d+) readable corpus documents`), func() int { return corpus.ReadableCount },
		"readable documents in the corpus (corpus.ReadableCount)"},
	{regexp.MustCompile(`(\d+) readable documents`), func() int { return corpus.ReadableCount },
		"readable documents in the corpus (corpus.ReadableCount)"},
}

// TestCorpusCountClaimsMatchTheCorpus is byb-a20's second check, and the one
// that closes all three recorded drifts at once.
//
// The corpus count was quoted in a design document's acceptance row and
// in doc comments across four Go files. It read 27 in every one of them through
// three successive documentation reconciliations, while internal/corpus grew
// past 30. The third reconciliation left the document hedging that its own figure
// was stale while the code went on presenting the same figure as current -- the
// two disagreeing about whether they disagreed.
//
// Nothing here pins prose. It pins numbers that are already written down, to
// the corpus they are already about.
func TestCorpusCountClaimsMatchTheCorpus(t *testing.T) {
	// Skipped by name, everywhere in the tree:
	//   .git       not source
	//   testdata/corpus  generated output (make corpus), gitignored.
	//   .claude    holds .claude/worktrees, local git worktrees checked out
	//              INSIDE this repo. Those are copies of the
	//              tree at some other commit; scanning them fails this test on
	//              figures that are correct on main. Same reason ci.yml scopes
	//              its gofmt gate to git ls-files.
	skipDir := map[string]bool{".git": true, ".claude": true}

	claims := 0
	files := map[string]bool{}
	walkErr := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDir[d.Name()] || path == "testdata/corpus" {
				return fs.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".go" && ext != ".md" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(raw), "\n") {
			for _, c := range corpusCountClaims {
				for _, m := range c.re.FindAllStringSubmatch(line, -1) {
					claims++
					files[path] = true
					got, err := strconv.Atoi(m[1])
					if err != nil {
						t.Errorf("%s:%d: %q: %v", path, i+1, m[0], err)
						continue
					}
					if got != c.want() {
						t.Errorf("%s:%d says %q; there are %d %s. Update the figure here, "+
							"not the constant in internal/corpus.",
							path, i+1, m[0], c.want(), c.what)
					}
				}
			}
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walking the tree: %v", walkErr)
	}

	// Without these, a scanner that walked the wrong tree, matched nothing, or
	// had its patterns quietly reworded out of existence would report a clean
	// pass over zero claims -- which is exactly the shape of the drift it is
	// here to catch.
	goFiles := 0
	for f := range files {
		if strings.HasSuffix(f, ".go") {
			goFiles++
		}
	}
	if goFiles < 3 {
		t.Errorf("corpus figures were found in only %d Go files; the doc comments in "+
			"optimize.go, optimize_test.go, linearize_test.go and stamp_test.go all quote "+
			"one, and a fix that reaches only the docs is what byb-5e8 had to leave behind",
			goFiles)
	}
	t.Logf("%d corpus figures pinned across %d files", claims, len(files))
}
