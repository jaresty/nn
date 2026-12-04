//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package cmd

import (
	"encoding/json"
	"errors"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExpiryGroupCLI(t *testing.T) {
	for _, scenario := range []string{"success", "gained", "lost", "edge-edit", "referrer-rescue", "preview-tamper", "approval-tamper", "busy", "retry", "retry-risk-change"} {
		t.Run(scenario, func(t *testing.T) {
			root, call := setupNotebook(t)
			makeNote := func(title string) *note.Note {
				return newTestNoteForCLI(note.GenerateID(), title, note.TypeObservation)
			}
			save := func(n *note.Note) { writeNoteFile(t, root, n); commitNoteFile(t, root, n) }
			past := time.Now().Add(-24 * time.Hour)
			source := makeNote("expiring source")
			source.Expires = &past
			source.Body = "- [ ] act\nOne trial improved with batching under load."
			save(source)
			dependent := makeNote("dependent")
			dependent.Expires = &past
			dependent.Links = []note.Link{{TargetID: source.ID, Type: "supports", Annotation: "bounded trial"}}
			save(dependent)
			home := makeNote("verified home")
			home.Body = "In this trial only, batching helped under load."
			home.Links = append([]note.Link{}, dependent.Links...)
			save(home)
			kept := makeNote("retained during use")
			kept.ExpiresWhen = "revalidate on change"
			save(kept)
			for _, class := range []string{"permanent", "reminder", "protocol"} {
				n := makeNote(class)
				n.Expires = &past
				switch class {
				case "protocol":
					n.Type = note.TypeProtocol
				case "permanent":
					n.Status = note.StatusPermanent
				case "reminder":
					n.Tags = []string{"reminder"}
				}
				save(n)
			}
			out, e := call("review", "expiry-preview")
			if e != nil {
				t.Fatal(e)
			}
			var q expiryProposal
			if e = json.Unmarshal([]byte(out), &q); e != nil {
				t.Fatal(e)
			}
			for _, x := range q.Plan.Items {
				if x.ID == source.ID {
					if !x.OpenTasks || len(x.Incoming) != 2 {
						t.Fatal("missing disclosed task or referrer")
					}
					for _, r := range x.Incoming {
						if r.Survives != (r.ID == home.ID) || len(r.Edges) != 1 {
							t.Fatal("wrong surviving referrer disposition")
						}
					}
				}
			}
			run := q.Plan.Run
			dir := filepath.Join(nnConfigDir(), "review-runs", run)
			apply := func() (string, error) { return call("review", "expiry-apply", run, q.Digest) }
			if _, e = apply(); e == nil {
				t.Fatal("unapproved apply")
			}
			if _, e = call("review", "expiry-approve", run, strings.Repeat("a", 64)); e == nil {
				t.Fatal("accepted wrong digest")
			}
			if _, e = call("review", "expiry-approve", run, q.Digest); e != nil {
				t.Fatal(e)
			}
			switch scenario {
			case "gained":
				kept.Links = home.Links
				save(kept)
			case "lost":
				home.Links = nil
				save(home)
			case "edge-edit":
				home.Links[0].Annotation = "other meaning"
				save(home)
			case "referrer-rescue":
				dependent.Expires = nil
				save(dependent)
			case "preview-tamper", "approval-tamper":
				name := "expiry-preview.json"
				if scenario == "approval-tamper" {
					name = "expiry-approval.json"
				}
				q.Plan.Items = q.Plan.Items[1:]
				b, _ := json.Marshal(q)
				if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
					t.Fatal(e)
				}
			case "busy":
				e = withNotebookLock(root, true, func() error {
					_, err := apply()
					if err == nil {
						t.Fatal("accepted concurrent writer")
					}
					return nil
				})
				if e != nil {
					t.Fatal(e)
				}
				return
			case "retry", "retry-risk-change":
				hook := filepath.Join(root, ".git/hooks/pre-commit")
				if e = os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); e != nil {
					t.Fatal(e)
				}
				if _, e = apply(); e == nil {
					t.Fatal("expected commit failure")
				}
				if e = os.Remove(hook); e != nil {
					t.Fatal(e)
				}
				if scenario == "retry-risk-change" {
					kept.Links = home.Links
					writeNoteFile(t, root, kept) // No new commit: force graph revalidation at journaled HEAD.
					before, _ := reviewGit(root, "rev-parse", "HEAD")
					out, e = apply()
					after, _ := reviewGit(root, "rev-parse", "HEAD")
					if e == nil || before != after || !strings.Contains(out, `"Outcome":"conflict"`) {
						t.Fatal("recovery ignored newly surviving reference")
					}
					return
				}
			case "success":
				fresh := makeNote("fresh arrival")
				fresh.Expires = &past
				save(fresh)
				defer func() {
					if _, e := os.Stat(filepath.Join(root, fresh.Filename())); e != nil {
						t.Error("fresh arrival removed")
					}
				}()
			}
			out, e = apply()
			if scenario != "success" && scenario != "retry" {
				if e == nil {
					t.Fatal("accepted stale or tampered proposal")
				}
				for _, n := range []*note.Note{source, dependent} {
					if _, e = os.Stat(filepath.Join(root, n.Filename())); e != nil {
						t.Fatal("partial unsafe deletion")
					}
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if strings.Count(out, `"Outcome":"applied"`) != 2 || strings.Count(out, `"Outcome":"protected"`) != 3 {
				t.Fatal("incorrect receipt", out)
			}
			for _, n := range []*note.Note{source, dependent} {
				if _, e = os.Stat(filepath.Join(root, n.Filename())); !errors.Is(e, os.ErrNotExist) {
					t.Fatal("expected deletion", e)
				}
			}
			for _, n := range []*note.Note{home, kept} {
				b, e := os.ReadFile(filepath.Join(root, n.Filename()))
				if e != nil || !strings.Contains(string(b), n.Body) {
					t.Fatal("lost retained claim")
				}
			}
			if e = os.Remove(filepath.Join(dir, "expiry.receipt")); e != nil {
				t.Fatal(e)
			}
			save(makeNote("later commit"))
			before, _ := reviewGit(root, "rev-parse", "HEAD")
			if _, e = apply(); e != nil {
				t.Fatal(e)
			}
			after, _ := reviewGit(root, "rev-parse", "HEAD")
			if before != after {
				t.Fatal("retry wrote another commit")
			}
		})
	}
}
