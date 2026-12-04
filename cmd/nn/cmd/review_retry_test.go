//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package cmd

import (
	"encoding/json"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewRetryAfterCommitBeforeReceipt(t *testing.T) {
	f := reviewFixtureFor(t, "delete")
	out, e := f.apply()
	if e != nil {
		t.Fatal(e)
	}
	var want reviewReceipt
	if e = json.Unmarshal([]byte(out), &want); e != nil {
		t.Fatal(e)
	}
	receipt := filepath.Join(nnConfigDir(), "review-runs", f.run, "apply-"+f.digest+"-0.receipt")
	if e = os.Remove(receipt); e != nil {
		t.Fatal(e)
	}
	later := newTestNoteForCLI(note.GenerateID(), "later", note.TypeObservation)
	writeNoteFile(t, f.root, later)
	commitNoteFile(t, f.root, later)
	before, _ := reviewGit(f.root, "rev-parse", "HEAD")
	out, e = f.apply()
	if e != nil {
		t.Fatal(e)
	}
	var got reviewReceipt
	if e = json.Unmarshal([]byte(out), &got); e != nil || got != want {
		t.Fatal("receipt mismatch", got, want, e)
	}
	after, _ := reviewGit(f.root, "rev-parse", "HEAD")
	if after != before {
		t.Fatal("retried already committed entry")
	}
}
func TestReviewApplyWrongNotebookAndChangedRevision(t *testing.T) {
	f := reviewFixtureFor(t, "clear-expiry")
	cfgDir := nnConfigDir()
	_, other := setupNotebook(t)
	t.Setenv("NN_CONFIG_DIR", cfgDir)
	if _, e := other("review", "apply", f.run, f.digest); e == nil || !strings.Contains(e.Error(), "mismatch") {
		t.Fatal("accepted other notebook", e)
	}
	n := f.notes[0]
	n.Body = "edited after approval"
	writeNoteFile(t, f.root, n)
	commitNoteFile(t, f.root, n)
	head, _ := reviewGit(f.root, "rev-parse", "HEAD")
	out, e := f.apply()
	if e == nil || !strings.Contains(out, "changed revision") {
		t.Fatal(out, e)
	}
	after, _ := reviewGit(f.root, "rev-parse", "HEAD")
	if head != after {
		t.Fatal("committed stale action")
	}
}
