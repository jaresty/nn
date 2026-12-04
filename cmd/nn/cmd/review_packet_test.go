package cmd

import (
	"encoding/json"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewPacket(t *testing.T) {
	dir, execute := setupNotebook(t)
	t.Setenv("NN_CONFIG_DIR", t.TempDir())
	for _, id := range []string{"a", "b", "c"} {
		n := newTestNoteForCLI(id, "fixture", note.TypeConcept)
		n.Body = "éé"
		writeNoteFile(t, dir, n)
	}
	call := func(args ...string) (string, error) {
		return execute(append([]string{"--notebook", "test", "review"}, args...)...)
	}
	out, err := call("start", "--bucket", "orphan")
	var m reviewManifest
	if err != nil || json.Unmarshal([]byte(out), &m) != nil || len(m.Candidates) != 3 {
		t.Fatal(out, err)
	}
	packet := func(flags ...string) string {
		t.Helper()
		s, e := call(append([]string{"packet", m.Run}, flags...)...)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	check := func(flags []string, ids string, oversize bool) string {
		t.Helper()
		s := packet(flags...)
		var p struct {
			Items []struct {
				Candidate reviewCandidate
				Body      string
			}
			Oversize      bool
			Run, Notebook string
		}
		if json.Unmarshal([]byte(s), &p) != nil || p.Run != m.Run || p.Notebook != m.Notebook || len(p.Items) != len(ids) || p.Oversize != oversize {
			t.Fatalf("wrong packet: %s", s)
		}
		for i, item := range p.Items {
			if item.Candidate.ID != ids[i:i+1] || item.Body != "\néé" || item.Candidate.Revision != m.Candidates[int(ids[i]-'a')].Revision {
				t.Fatalf("wrong item: %+v", item)
			}
		}
		return s
	}
	flags := []string{"--max-notes", "2", "--max-body-bytes", "10"}
	if check(flags, "ab", false) != packet(flags...) {
		t.Fatal("unstable refetch")
	}
	check([]string{"--max-body-bytes", "7"}, "a", false)
	check([]string{"--max-body-bytes", "3"}, "a", true)
	check([]string{"--max-notes", "1"}, "a", false)
	if _, err = call("decide", m.Run, "b", m.Candidates[1].Revision, "keep", "fixture"); err != nil {
		t.Fatal(err)
	}
	check(flags, "ac", false)
	path := filepath.Join(dir, m.Candidates[2].File)
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	out, err = call("packet", m.Run)
	if err == nil || json.Valid([]byte(out)) {
		t.Fatalf("missing second candidate published packet: %s", out)
	}
}
