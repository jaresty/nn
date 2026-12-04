package cmd

import (
	"bytes"
	"encoding/json"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewProtectedEntries(t *testing.T) {
	for _, kind := range []string{"protocol", "permanent", "reminder", "open-task", "closed-task"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			n := newTestNoteForCLI(note.GenerateID(), kind, note.TypeObservation)
			switch kind {
			case "protocol":
				n.Type = note.TypeProtocol
			case "permanent":
				n.Status = note.StatusPermanent
			case "reminder":
				n.Tags = []string{"reminder"}
			case "open-task":
				n.Body = "- [ ] unfinished"
			case "closed-task":
				n.Body = "- [x] finished"
			}
			writeNoteFile(t, dir, n)
			if _, _, _, e := reviewScan(dir, n.ID); e == nil {
				t.Fatal("accepted protected note")
			}
		})
	}
}
func TestReviewRevisionIncludesOpaqueMetadata(t *testing.T) {
	dir, call := setupNotebook(t)
	n := newTestNoteForCLI(note.GenerateID(), "revision", note.TypeObservation)
	writeNoteFile(t, dir, n)
	out, e := call("review", "start", "--bucket", "orphan")
	if e != nil {
		t.Fatal(e)
	}
	var m reviewManifest
	if e = json.Unmarshal([]byte(out), &m); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(dir, n.Filename())
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p, bytes.Replace(b, []byte("---\n"), []byte("---\ncustom: changed\n"), 1), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = call("review", "next", m.Run); e == nil {
		t.Fatal("accepted changed bytes")
	}
	x := m.Candidates[0]
	if _, e = call("review", "decide", m.Run, x.ID, x.Revision, "delete", "test"); e == nil {
		t.Fatal("accepted stale decision")
	}
}
