package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"slices"
	"strings"
	"time"

	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
)

type reviewPlan struct {
	Notebook, Run string
	Entries       []reviewDecision
}
type reviewIntent struct {
	Parent, File, Before, After string
	Stamp                       time.Time
}
type reviewReceipt struct{ ID, Action, Outcome, Detail string }

func syncReviewDir(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func reviewGit(root string, args ...string) (string, error) {
	c := exec.Command("git", append([]string{"--literal-pathspecs", "-C", root}, args...)...)
	out, e := c.CombinedOutput()
	if e != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], e, out)
	}
	return strings.TrimSpace(string(out)), nil
}
func rawReviewHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func validReviewKey(s string, n int) bool {
	_, e := hex.DecodeString(s)
	return len(s) == n && e == nil && strings.ToLower(s) == s
}
func newReviewApply(s *rootState) *cobra.Command {
	return &cobra.Command{Use: "apply RUN DIGEST", Short: "Apply exactly the approved entries; retry with the same digest", Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, a []string) error {
		if !validReviewKey(a[0], 32) || !validReviewKey(a[1], 64) {
			return errors.New("invalid run or digest")
		}
		root, e := filepath.EvalSymlinks(s.notebookDir)
		if e != nil {
			return e
		}
		root, e = filepath.Abs(root)
		if e != nil {
			return e
		}
		dir := filepath.Join(nnConfigDir(), "review-runs", a[0])
		var p reviewPlan
		var m reviewManifest
		if e = reviewRead(filepath.Join(dir, "approval-"+a[1]+".json"), &p); e != nil {
			return e
		}
		if e = reviewRead(filepath.Join(dir, "manifest.json"), &m); e != nil {
			return e
		}
		digest, e := reviewHash(p)
		if e != nil || digest != a[1] || p.Run != a[0] || p.Notebook != root || m.Run != p.Run || m.Notebook != root {
			return errors.New("approval mismatch")
		}
		seen := map[string]bool{}
		for _, d := range p.Entries {
			if seen[d.ID] || (d.Action != "delete" && d.Action != "clear-expiry") {
				return errors.New("invalid approved action")
			}
			seen[d.ID] = true
			found := false
			for i, x := range m.Candidates {
				if x.ID == d.ID && x.Revision == d.Revision {
					var recorded reviewDecision
					if e = reviewRead(filepath.Join(dir, fmt.Sprintf("decision-%d.json", i)), &recorded); e != nil || recorded != d {
						return errors.New("decision mismatch")
					}
					found = true
					break
				}
			}
			if !found {
				return errors.New("not a frozen candidate")
			}
		}
		top, e := reviewGit(root, "rev-parse", "--show-toplevel")
		if e != nil || top != root {
			return errors.New("apply requires a git notebook root")
		}
		var failed bool
		for i, d := range p.Entries {
			base := filepath.Join(dir, fmt.Sprintf("apply-%s-%d", digest, i))
			var r reviewReceipt
			e = reviewRead(base+".receipt", &r)
			if errors.Is(e, os.ErrNotExist) {
				r = reviewReceipt{ID: d.ID, Action: d.Action}
				commit, conflict, e := applyReviewEntry(root, base, d, fmt.Sprintf("nn review %s %s %d", p.Run, digest, i))
				if e != nil {
					return e
				}
				if conflict != "" {
					r.Outcome = "conflict"
					r.Detail = conflict
				} else {
					r.Outcome = "applied"
					r.Detail = commit
				}
				if e = reviewPublish(base+".receipt", r); e != nil {
					return e
				}
			} else if e != nil {
				return e
			}
			if e = json.NewEncoder(outWriter(c)).Encode(r); e != nil {
				return e
			}
			failed = failed || r.Outcome != "applied"
		}
		if failed {
			return errors.New("review conflicts; see entry receipts")
		}
		return nil
	}}
}

// Scan files, not the permissive listing cache: unreadable/ambiguous evidence
// cannot establish that no backlink exists. Never use cascading backend.Delete.
func reviewScan(root, id string) (string, *note.Note, []byte, error) {
	ents, e := os.ReadDir(root)
	if e != nil {
		return "", nil, nil, e
	}
	var file string
	var target *note.Note
	var raw []byte
	for _, ent := range ents {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".md") {
			continue
		}
		if !ent.Type().IsRegular() {
			return "", nil, nil, fmt.Errorf("nonregular file %s", ent.Name())
		}
		b, e := os.ReadFile(filepath.Join(root, ent.Name()))
		if e != nil {
			return "", nil, nil, e
		}
		n, e := note.Parse(b)
		if e != nil {
			return "", nil, nil, fmt.Errorf("unreadable note %s", ent.Name())
		}
		for _, l := range n.Links {
			if l.TargetID == id {
				return "", nil, nil, fmt.Errorf("backlink from %s", n.ID)
			}
		}
		if n.ID == id {
			if target != nil {
				return "", nil, nil, errors.New("duplicate note ID")
			}
			if n.Status == note.StatusPermanent || n.Type == note.TypeProtocol || slices.Contains(n.Tags, "reminder") || note.HasCheckbox(n.Body) {
				return "", nil, nil, errors.New("protected note")
			}
			file, target, raw = ent.Name(), n, b
		}
	}
	return file, target, raw, nil
}
func applyReviewEntry(root, base string, d reviewDecision, msg string) (commit, conflict string, err error) {
	var j reviewIntent
	err = reviewRead(base+".intent", &j)
	fresh := errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return "", "", err
	}
	head, e := reviewGit(root, "rev-parse", "HEAD")
	if e != nil {
		return "", "", e
	}
	if !fresh && head != j.Parent {
		// A process may die after commit but before publishing its receipt.
		// Check the direct child of the journaled parent, even after later commits.
		if id, err := verifiedReviewCommit(root, j, msg); err == nil && id != "" {
			return id, "", nil
		}
		return "", "HEAD changed after journal; inspect manually", nil
	}
	file, n, b, e := reviewScan(root, d.ID)
	if e != nil {
		return "", e.Error(), nil
	}
	if fresh {
		if n == nil {
			return "", "note missing", nil
		}
		if rawReviewHash(b) != d.Revision {
			return "", "changed revision", nil
		}
		status, e := reviewGit(root, "status", "--porcelain=v1", "--", file)
		if e != nil {
			return "", "", e
		}
		if status != "" {
			return "", "target not clean and tracked", nil
		}
		if _, e = reviewGit(root, "ls-files", "--error-unmatch", "--", file); e != nil {
			return "", "target not tracked", nil
		}
		j = reviewIntent{Parent: head, File: file, Before: rawReviewHash(b), Stamp: time.Now().UTC()}
		if d.Action == "clear-expiry" {
			if n.Expires == nil {
				return "", "no expiry date", nil
			}
			after, e := reviewAfter(b, j.Stamp)
			if e != nil {
				return "", "", e
			}
			j.After = rawReviewHash(after)
		}
		if e = reviewPublish(base+".intent", j); e != nil {
			return "", "", e
		}
	}
	// Anchor a recovered intent to the approved bytes in Git, not mutable journal fields.
	if j.Before != d.Revision || !validReviewKey(j.Parent, 40) && !validReviewKey(j.Parent, 64) {
		return "", "invalid journal preimage", nil
	}
	if filepath.Base(j.File) != j.File || !strings.HasSuffix(j.File, ".md") {
		return "", "invalid journal path", nil
	}
	pre, e := exec.Command("git", "-C", root, "cat-file", "blob", j.Parent+":"+j.File).Output()
	if e != nil || rawReviewHash(pre) != d.Revision {
		return "", "git preimage differs from frozen bytes", nil
	}
	if d.Action == "clear-expiry" {
		post, e := reviewAfter(pre, j.Stamp)
		if e != nil || rawReviewHash(post) != j.After {
			return "", "invalid journal postimage", nil
		}
	} else if j.After != "" {
		return "", "invalid delete postimage", nil
	}
	path := filepath.Join(root, j.File)
	if n != nil && file != j.File {
		return "", "target moved", nil
	}
	current := ""
	if n != nil {
		current = rawReviewHash(b)
	} else if _, e = os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		return "", "journal path occupied", nil
	}
	if current != j.After {
		if current != j.Before {
			return "", "journal revision conflict", nil
		}
		if d.Action == "delete" {
			e = os.Remove(path)
		} else {
			data, x := reviewAfter(b, j.Stamp)
			if x != nil || rawReviewHash(data) != j.After {
				return "", "journal postimage mismatch", nil
			}
			e = replaceReviewFile(path, data)
		}
		if e != nil {
			return "", "", e
		}
		if e = syncReviewDir(root); e != nil {
			return "", "", e
		}
	}
	// --only commits this tracked path, never pre-existing staged changes.
	if _, e = reviewGit(root, "commit", "--only", "-m", msg, "--", j.File); e != nil {
		return "", "", e
	}
	commit, e = verifiedReviewCommit(root, j, msg)
	if e != nil {
		return "", "", e
	}
	if commit == "" {
		return "", "commit postimage could not be verified", nil
	}
	return commit, "", nil
}

// Verify the parent, operation marker, only changed path and committed postimage.
func verifiedReviewCommit(root string, j reviewIntent, msg string) (string, error) {
	if (!validReviewKey(j.Parent, 40) && !validReviewKey(j.Parent, 64)) || filepath.Base(j.File) != j.File {
		return "", errors.New("invalid journal")
	}
	ids, e := reviewGit(root, "log", "--format=%H", "--fixed-strings", "--grep="+msg, j.Parent+"..HEAD")
	if e != nil {
		return "", e
	}
	for _, id := range strings.Fields(ids) {
		row, e := reviewGit(root, "show", "-s", "--format=%P%n%s", id)
		if e != nil {
			return "", e
		}
		if row != j.Parent+"\n"+msg {
			continue
		}
		names, e := exec.Command("git", "-C", root, "diff-tree", "--no-commit-id", "--name-only", "--no-renames", "-z", "-r", id).Output()
		if e != nil {
			return "", e
		}
		if string(names) != j.File+"\x00" {
			continue
		}
		if j.After == "" {
			item, e := reviewGit(root, "ls-tree", id, "--", j.File)
			if e == nil && item == "" {
				return id, nil
			}
		} else {
			b, e := exec.Command("git", "-C", root, "cat-file", "blob", id+":"+j.File).Output()
			if e == nil && rawReviewHash(b) == j.After {
				return id, nil
			}
		}
	}
	return "", nil
}

// Edit only the two scalar header lines, preserving opaque metadata and body bytes.
func reviewAfter(b []byte, stamp time.Time) ([]byte, error) {
	lines := bytes.SplitAfter(b, []byte("\n"))
	if len(lines) < 2 || string(lines[0]) != "---\n" {
		return nil, errors.New("unsupported frontmatter")
	}
	modified, expires := 0, 0
	for i := 1; i < len(lines); i++ {
		line := string(lines[i])
		if strings.TrimSpace(line) == "---" {
			break
		}
		switch {
		case strings.HasPrefix(line, "expires: "):
			lines[i] = nil
			expires++
		case strings.HasPrefix(line, "modified: "):
			lines[i] = []byte("modified: " + stamp.Format(time.RFC3339Nano) + "\n")
			modified++
		}
	}
	if modified != 1 || expires != 1 {
		return nil, errors.New("expected single modified and expiry scalars")
	}
	after := bytes.Join(lines, nil)
	n, e := note.Parse(after)
	if e != nil || n.Expires != nil || !n.Modified.Equal(stamp) {
		return nil, errors.New("invalid expiry postimage")
	}
	return after, nil
}
func replaceReviewFile(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".review-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	info, e := os.Stat(path)
	if e == nil {
		e = f.Chmod(info.Mode().Perm())
	}
	if e == nil {
		_, e = f.ReadFrom(bytes.NewReader(b))
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
