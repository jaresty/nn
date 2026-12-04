//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package cmd

import (
	"encoding/json"
	"errors"
	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type applyFixture struct {
	root, run, digest string
	call              func(...string) (string, error)
	notes             []*note.Note
}

func reviewFixtureFor(t *testing.T, actions ...string) applyFixture {
	t.Helper()
	root, call := setupNotebook(t)
	var notes []*note.Note
	for _, a := range actions {
		n := newTestNoteForCLI(note.GenerateID(), a, note.TypeObservation)
		past := time.Now().UTC().Add(-24 * time.Hour)
		n.Expires = &past
		writeNoteFile(t, root, n)
		commitNoteFile(t, root, n)
		notes = append(notes, n)
	}
	cmd := func(args ...string) string {
		t.Helper()
		v, e := call(append([]string{"review"}, args...)...)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	var m reviewManifest
	if e := json.Unmarshal([]byte(cmd("start", "--bucket", "expired,orphan")), &m); e != nil {
		t.Fatal(e)
	}
	if len(m.Candidates) != len(actions) {
		t.Fatal("duplicate candidates")
	}
	for _, x := range m.Candidates {
		for i, n := range notes {
			if n.ID == x.ID {
				cmd("decide", m.Run, x.ID, x.Revision, actions[i], "test")
			}
		}
	}
	var p struct{ Digest string }
	if e := json.Unmarshal([]byte(cmd("proposal", m.Run)), &p); e != nil {
		t.Fatal(e)
	}
	cmd("approve", m.Run, p.Digest)
	return applyFixture{root, m.Run, p.Digest, call, notes}
}
func (f applyFixture) apply() (string, error) { return f.call("review", "apply", f.run, f.digest) }
func TestReviewApplyRecovery(t *testing.T) {
	f := reviewFixtureFor(t, "clear-expiry", "delete")
	newMatch := newTestNoteForCLI(note.GenerateID(), "new match", note.TypeObservation)
	writeNoteFile(t, f.root, newMatch)
	commitNoteFile(t, f.root, newMatch)
	extra := filepath.Join(f.root, "unrelated")
	if e := os.WriteFile(extra, []byte("already staged"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := reviewGit(f.root, "add", "unrelated"); e != nil {
		t.Fatal(e)
	}
	hook := filepath.Join(f.root, ".git/hooks/pre-commit")
	if e := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := f.apply(); e == nil {
		t.Fatal("expected interrupted commit")
	}
	if e := os.Remove(hook); e != nil {
		t.Fatal(e)
	}
	out, e := f.apply()
	if e != nil || strings.Count(out, `"Outcome":"applied"`) != 2 {
		t.Fatalf("recovery: %v %s", e, out)
	}
	head, _ := reviewGit(f.root, "rev-parse", "HEAD")
	out, e = f.apply()
	after, _ := reviewGit(f.root, "rev-parse", "HEAD")
	if e != nil || after != head {
		t.Fatal("duplicate apply", e, out)
	}
	staged, _ := reviewGit(f.root, "diff", "--cached", "--name-only")
	if staged != "unrelated" {
		t.Fatal("consumed unrelated changes", staged)
	}
	if _, e = os.Stat(filepath.Join(f.root, newMatch.Filename())); e != nil {
		t.Fatal("new match changed")
	}
	if _, e = os.Stat(filepath.Join(f.root, f.notes[1].Filename())); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("not deleted")
	}
	data, e := os.ReadFile(filepath.Join(f.root, f.notes[0].Filename()))
	if e != nil {
		t.Fatal(e)
	}
	n, e := note.Parse(data)
	if e != nil || n.Expires != nil {
		t.Fatal("expiry not cleared")
	}
}
func TestReviewApplyBacklinkConflict(t *testing.T) {
	f := reviewFixtureFor(t, "delete")
	src := newTestNoteForCLI(note.GenerateID(), "source", note.TypeConcept)
	src.Links = []note.Link{{TargetID: f.notes[0].ID, Type: "supports"}}
	writeNoteFile(t, f.root, src)
	commitNoteFile(t, f.root, src)
	out, e := f.apply()
	if e == nil || !strings.Contains(out, "backlink") {
		t.Fatal(out, e)
	}
	if _, e = os.Stat(filepath.Join(f.root, f.notes[0].Filename())); e != nil {
		t.Fatal(e)
	}
}
func TestReviewApplyRejectsAlteredApproval(t *testing.T) {
	f := reviewFixtureFor(t, "delete")
	path := filepath.Join(nnConfigDir(), "review-runs", f.run, "approval-"+f.digest+".json")
	var p reviewPlan
	if e := reviewRead(path, &p); e != nil {
		t.Fatal(e)
	}
	p.Entries[0].Reason = "edited"
	b, _ := json.Marshal(p)
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.apply(); e == nil {
		t.Fatal("altered approval accepted")
	}
}

// Git invokes the child while real apply holds its lock, before the commit.
func TestReviewConcurrentNormalWriter(t *testing.T) {
	if cfg := os.Getenv("NN_REVIEW_TEST_CHILD_CFG"); cfg != "" && os.Getenv("NN_REVIEW_TEST_CHILD") == "1" {
		c := NewRootCmdForTest(cfg)
		c.SetArgs([]string{"new", "--title", "racing note", "--no-edit"})
		e := c.Execute()
		if e == nil || !strings.Contains(e.Error(), "cannot lock notebook") {
			t.Fatalf("concurrent new was not excluded: %v", e)
		}
		return
	}
	f := reviewFixtureFor(t, "delete")
	alt := t.TempDir()
	cfg := filepath.Join(alt, "config.toml")
	b, e := os.ReadFile(filepath.Join(nnConfigDir(), "config.toml"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(cfg, b, 0600); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("NN_REVIEW_TEST_BINARY", exe)
	t.Setenv("NN_REVIEW_TEST_CHILD_CFG", cfg)
	t.Setenv("NN_REVIEW_TEST_ALT", alt)
	hook := filepath.Join(f.root, ".git/hooks/pre-commit")
	if e = os.WriteFile(hook, []byte("#!/bin/sh\nNN_REVIEW_TEST_CHILD=1 NN_CONFIG_DIR=\"$NN_REVIEW_TEST_ALT\" exec \"$NN_REVIEW_TEST_BINARY\" -test.run '^TestReviewConcurrentNormalWriter$'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	if out, e := f.apply(); e != nil {
		t.Fatal(out, e)
	}
}
func TestNotebookWriterBoundaryCrossConfig(t *testing.T) {
	root, cfg := setupNotebookWithCfg(t)
	other := t.TempDir()
	b, e := os.ReadFile(cfg)
	if e != nil {
		t.Fatal(e)
	}
	alt := filepath.Join(other, "config.toml")
	if e = os.WriteFile(alt, b, 0600); e != nil {
		t.Fatal(e)
	}
	outer := &cobra.Command{Use: "outer", RunE: func(_ *cobra.Command, _ []string) error {
		t.Setenv("NN_CONFIG_DIR", other)
		for _, args := range [][]string{{"new", "--title", "busy", "--no-edit"}, {"link", "a", "b"}, {"update", "a"}, {"delete", "a", "--confirm"}, {"review", "apply", strings.Repeat("a", 32), strings.Repeat("b", 64)}} {
			inner := NewRootCmdForTest(alt)
			inner.SetArgs(args)
			e := inner.Execute()
			if e == nil || !strings.Contains(e.Error(), "cannot lock notebook") {
				t.Fatalf("%s bypass: %v", args, e)
			}
		}
		return nil
	}}
	wrapNotebookCommands(outer, &rootState{notebookDir: root})
	if e = outer.Execute(); e != nil {
		t.Fatal(e)
	}
}
