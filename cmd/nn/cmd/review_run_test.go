package cmd

import (
	"encoding/json"
	"fmt"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReviewRunSignal(t *testing.T) {
	dir, execute := setupNotebook(t)
	cfg := t.TempDir()
	t.Setenv("NN_CONFIG_DIR", cfg)
	for i := 0; i < 2; i++ {
		writeNoteFile(t, dir, newTestNoteForCLI(note.GenerateID(), "fixture", note.TypeConcept))
	}
	call := func(args ...string) map[string]json.RawMessage {
		t.Helper()
		out, err := execute(args...)
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]json.RawMessage
		if err = json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	run := func(args ...string) map[string]json.RawMessage {
		return call(append([]string{"--notebook", "test", "review"}, args...)...)
	}
	m := run("start", "--bucket", "orphan")
	var id string
	var xs []reviewCandidate
	if json.Unmarshal(m["Run"], &id) != nil || json.Unmarshal(m["Candidates"], &xs) != nil || len(xs) != 2 {
		t.Fatal(m)
	}
	check := func(s map[string]json.RawMessage, state string) []string {
		t.Helper()
		var c struct {
			State string
			Next  []string `json:"next_command"`
		}
		if json.Unmarshal(s["continuation"], &c) != nil || c.State != state || (state != "continue" && len(c.Next) != 0) {
			t.Fatalf("want %s: %s", state, s["continuation"])
		}
		return c.Next
	}
	decide := func(i int, action string) map[string]json.RawMessage {
		d := run("decide", id, xs[i].ID, xs[i].Revision, action, "fixture")
		s := run("status", id)
		if len(d) != 3 || s["decisions"] == nil || s["pending"] == nil || string(d["progress"]) != string(s["progress"]) || string(d["continuation"]) != string(s["continuation"]) {
			t.Fatalf("saved/status mismatch %v %v", d, s)
		}
		return d
	}
	d := decide(0, "defer")
	argv := check(d, "continue")
	t.Setenv("NN_NOTEBOOK", "nonexistent")
	t.Run("named read", func(t *testing.T) {
		out, err := execute(argv[1:]...)
		if err != nil || !strings.Contains(out, xs[1].ID) {
			t.Errorf("suggested read failed: %v", err)
		}
	})
	path := filepath.Join(dir, xs[1].File)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check(run("status", id), "blocked")
	if err = os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	check(run("status", id), "blocked")
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	d = decide(1, "keep")
	check(d, "triage_complete")
	var p map[string]int
	if json.Unmarshal(d["progress"], &p) != nil || !reflect.DeepEqual(p, map[string]int{"decided": 2, "deferred": 1, "pending": 0, "total": 2}) {
		t.Fatal(p)
	}
}

func TestReviewRunResumeFrozen(t *testing.T) {
	dir, execute := setupNotebook(t)
	t.Setenv("NN_CONFIG_DIR", t.TempDir())
	for i := 0; i < 31; i++ {
		n := newTestNoteForCLI(note.GenerateID(), fmt.Sprint(i), note.TypeConcept)
		writeNoteFile(t, dir, n)
	}
	if _, e := reviewGit(dir, "add", "."); e != nil {
		t.Fatal(e)
	}
	if _, e := reviewGit(dir, "commit", "-m", "31 synthetic notes"); e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) string {
		t.Helper()
		out, e := execute(append([]string{"review"}, args...)...)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	var m reviewManifest
	if e := json.Unmarshal([]byte(run("start", "--bucket", "orphan")), &m); e != nil {
		t.Fatal(e)
	}
	if len(m.Candidates) != 31 {
		t.Fatal(len(m.Candidates))
	}
	for i, x := range m.Candidates[:4] {
		out := run("decide", m.Run, x.ID, x.Revision, "delete", "fixture decision")
		for _, response := range []string{out, run("status", m.Run)} {
			var v struct {
				Progress     struct{ Pending int }
				Continuation struct {
					State string
					Next  []string `json:"next_command"`
				}
			}
			if e := json.Unmarshal([]byte(response), &v); e != nil || v.Progress.Pending != 30-i || v.Continuation.State != "continue" || fmt.Sprint(v.Continuation.Next) != fmt.Sprint([]string{"nn", "review", "next", m.Run}) {
				t.Fatalf("inconsistent continuation: %+v %v", v, e)
			}
		}
	}
	writeNoteFile(t, dir, newTestNoteForCLI(note.GenerateID(), "later", note.TypeConcept))
	var s struct {
		Pending   []string
		Decisions []reviewDecision
	}
	if e := json.Unmarshal([]byte(run("status", m.Run)), &s); e != nil || len(s.Pending) != 27 || len(s.Decisions) != 4 {
		t.Fatalf("resume: %+v %v", s, e)
	}
	var n struct{ Candidate reviewCandidate }
	if e := json.Unmarshal([]byte(run("next", m.Run)), &n); e != nil || n.Candidate.ID != s.Pending[0] {
		t.Fatalf("next: %+v %v", n, e)
	}
	for _, x := range m.Candidates[4:] {
		run("decide", m.Run, x.ID, x.Revision, "keep", "still useful")
	}
	var proposal struct{ Digest string }
	if e := json.Unmarshal([]byte(run("proposal", m.Run, s.Decisions[0].ID, s.Decisions[1].ID)), &proposal); e != nil {
		t.Fatal(e)
	}
	if _, e := execute("review", "approve", m.Run, proposal.Digest); e == nil {
		t.Fatal("partial approval broadened")
	}
	run("approve", m.Run, proposal.Digest, s.Decisions[0].ID, s.Decisions[1].ID)
	for _, x := range m.Candidates {
		if paths, err := filepath.Glob(filepath.Join(dir, x.ID+"*.md")); err != nil || len(paths) != 1 {
			t.Fatalf("missing candidate %s", x.ID)
		}
	}
	checkReceiptState := func(want, detail string) {
		t.Helper()
		var payload struct {
			Continuation struct {
				State, Message string
				Next           []string `json:"next_command"`
			}
		}
		if err := json.Unmarshal([]byte(run("status", m.Run)), &payload); err != nil {
			t.Fatal(err)
		}
		c := payload.Continuation
		if c.State != want || !strings.Contains(c.Message, detail) || (want == "blocked" && len(c.Next) != 0) || (want == "awaiting_approval" && (len(c.Next) < 3 || c.Next[2] != "proposal")) {
			t.Errorf("want %s identifying %q: %+v", want, detail, c)
		}
	}
	checkReceiptState("awaiting_approval", "") // recorded approval must not suggest apply
	base := filepath.Join(nnConfigDir(), "review-runs", m.Run, "apply-"+strings.Repeat("a", 64)+"-0")
	if err := os.WriteFile(base+".intent", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	checkReceiptState("blocked", filepath.Base(base)+".intent")
	if err := reviewPublish(base+".receipt", reviewReceipt{ID: s.Decisions[0].ID, Action: "delete", Outcome: "conflict", Detail: "fixture conflict"}); err != nil {
		t.Fatal(err)
	}
	checkReceiptState("blocked", s.Decisions[0].ID)
	run("apply", m.Run, proposal.Digest)
	// The other digest succeeded for this ID: its old conflict is history.
	var signal struct {
		Continuation struct {
			State string
			Next  []string `json:"next_command"`
		}
	}
	if err := json.Unmarshal([]byte(run("status", m.Run)), &signal); err != nil {
		t.Fatal(err)
	}
	if signal.Continuation.State != "awaiting_approval" || len(signal.Continuation.Next) < 2 {
		t.Fatal(signal)
	}
	out, err := execute(signal.Continuation.Next[1:]...)
	if err != nil {
		t.Fatal(err)
	}
	var remaining struct{ Plan reviewPlan }
	if err := json.Unmarshal([]byte(out), &remaining); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(remaining.Plan.Entries, s.Decisions[2:4]) {
		t.Fatalf("remaining proposal includes wrong entries: %v", remaining.Plan.Entries)
	}
	for i, x := range m.Candidates {
		paths, _ := filepath.Glob(filepath.Join(dir, x.ID+"*.md"))
		if (len(paths) == 0) != (i < 2) {
			t.Fatalf("unexpected write %s", x.ID)
		}
		if i >= 2 {
			b, e := os.ReadFile(paths[0])
			if e != nil || rawReviewHash(b) != x.Revision {
				t.Fatalf("unapproved write: %s", x.ID)
			}
		}
	}
}
