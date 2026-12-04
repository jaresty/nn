//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package cmd

import (
	"bytes"
	"fmt"
	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A separate process is necessary: NN_CONFIG_DIR controls gitlocal's inner lock.
func TestGraphWriterChild(t *testing.T) {
	if os.Getenv("NN_GRAPH_WRITER_CHILD") != "1" {
		return
	}
	c := NewRootCmd(os.Getenv("NN_GRAPH_CONFIG"))
	if ready := os.Getenv("NN_GRAPH_READY"); ready != "" {
		command, _, e := c.Find([]string{"graph", "apply"})
		if e != nil {
			t.Fatal(e)
		}
		run := command.RunE
		command.RunE = func(cmd *cobra.Command, args []string) error {
			if e := os.WriteFile(ready, nil, 0600); e != nil {
				return e
			}
			return run(cmd, args)
		}
	}
	c.SetArgs([]string{"graph", "apply", os.Getenv("NN_GRAPH_MANIFEST"), "--commit"})
	if e := c.Execute(); e != nil {
		t.Fatal(e)
	}
}
func TestGraphReviewWriterOrdering(t *testing.T) {
	for _, first := range []string{"graph", "review"} {
		t.Run(first, func(t *testing.T) {
			f := reviewFixtureFor(t, "delete")
			d := t.TempDir()
			alias := filepath.Join(d, "alias")
			if err := os.Symlink(f.root, alias); err != nil {
				t.Fatal(err)
			}
			cfg := filepath.Join(d, "config.toml")
			manifest := filepath.Join(d, "manifest.yaml")
			source := newTestNoteForCLI(note.GenerateID(), "source", note.TypeConcept)
			writeNoteFile(t, f.root, source)
			commitNoteFile(t, f.root, source)
			put := func(p, s string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(p, []byte(s), mode); err != nil {
					t.Fatal(err)
				}
			}
			put(cfg, fmt.Sprintf("[notebooks]\ndefault='alias'\n[notebooks.alias]\npath=%q\nbackend='gitlocal'\n", alias), 0600)
			put(manifest, fmt.Sprintf("edges:\n- from: existing:%s\n  to: existing:%s\n  type: supports\n  annotation: fixture\n", source.ID, f.notes[0].ID), 0600)
			graph := exec.Command(os.Args[0], "-test.run=^TestGraphWriterChild$")
			graph.Env = append(os.Environ(), "NN_GRAPH_WRITER_CHILD=1", "NN_CONFIG_DIR="+d, "NN_GRAPH_CONFIG="+cfg, "NN_GRAPH_MANIFEST="+manifest)
			target := filepath.Join(f.root, f.notes[0].Filename())
			entered := filepath.Join(d, "entered")
			release := filepath.Join(d, "release")
			put(filepath.Join(f.root, ".git/hooks/pre-commit"), fmt.Sprintf("#!/bin/sh\ntouch %q\nwhile [ ! -f %q ]; do sleep .02; done\n", entered, release), 0700)
			done := make(chan error, 1)
			defer os.WriteFile(release, nil, 0600)
			waitFor := func(file string) {
				t.Helper()
				deadline := time.Now().Add(8 * time.Second)
				for {
					if _, e := os.Stat(file); e == nil {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("did not reach barrier %s", file)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			if first == "review" {
				go func() { _, e := f.apply(); done <- e }()
				waitFor(entered)
				ready := filepath.Join(d, "graph-ready")
				graph.Env = append(graph.Env, "NN_GRAPH_READY="+ready)
				var out bytes.Buffer
				graph.Stdout = &out
				graph.Stderr = &out
				if e := graph.Start(); e != nil {
					t.Fatal(e)
				}
				waitFor(ready)
				put(release, "", 0600)
				if e := <-done; e != nil {
					t.Fatal(e)
				}
				if err := graph.Wait(); err == nil || !strings.Contains(out.String(), "read existing target") {
					t.Fatalf("graph did not reject deleted target: %v %s", err, out.String())
				}
				return
			}
			go func() { done <- graph.Run() }()
			waitFor(entered)
			if _, e := f.call("list"); e != nil {
				t.Fatal("pure read blocked", e)
			}
			if _, err := f.apply(); err == nil || !strings.Contains(err.Error(), "lock") {
				t.Fatal("approval bypassed active writer", err)
			}
			put(release, "", 0600)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			out, _ := f.apply()
			if !strings.Contains(out, "conflict") {
				t.Fatal("new backlink not protected", out)
			}
			if _, err := os.Stat(target); err != nil {
				t.Fatal(err)
			}
		})
	}
}
