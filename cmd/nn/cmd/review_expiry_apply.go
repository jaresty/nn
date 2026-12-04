package cmd

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
)

type expiryProposal struct {
	Plan   expiryPlan `json:"plan"`
	Digest string     `json:"digest"`
}
type expiryIntent struct{ Parent, Digest string }

func newExpiryAction(s *rootState, apply bool) *cobra.Command {
	op := "expiry-approve"
	if apply {
		op = "expiry-apply"
	}
	return &cobra.Command{Use: op + " RUN DIGEST", Args: cobra.ExactArgs(2), RunE: func(c *cobra.Command, a []string) error {
		run, digest := a[0], a[1]
		if !validReviewKey(run, 32) || !validReviewKey(digest, 64) {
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
		dir := filepath.Join(nnConfigDir(), "review-runs", run)
		var q expiryProposal
		if e = reviewRead(filepath.Join(dir, "expiry-preview.json"), &q); e != nil {
			return e
		}
		h, e := reviewHash(q.Plan)
		if e != nil || h != digest || q.Digest != h || q.Plan.Run != run || q.Plan.Notebook != root || q.Plan.Policy != "expired-delete/v2" {
			return errors.New("expiry proposal mismatch; generate a fresh preview")
		}
		approval := filepath.Join(dir, "expiry-approval.json")
		if !apply {
			if e = reviewPublish(approval, q); e != nil && !errors.Is(e, os.ErrExist) {
				return e
			}
		}
		var approved expiryProposal
		if e = reviewRead(approval, &approved); e != nil {
			return e
		}
		if !reflect.DeepEqual(q, approved) {
			return errors.New("expiry approval mismatch")
		}
		if !apply {
			return json.NewEncoder(outWriter(c)).Encode(map[string]string{"approved": digest})
		}
		return applyExpiryGroup(c, dir, q)
	}}
}

// Byte output is necessary for NUL-delimited Git paths: never trim or split filenames on whitespace.
func expiryGit(root string, args ...string) ([]byte, error) {
	return exec.Command("git", append([]string{"--literal-pathspecs", "-C", root}, args...)...).Output()
}
func expiryBlob(b []byte, long bool) string {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "blob %d\x00", len(b))
	buf.Write(b)
	if long {
		v := sha256.Sum256(buf.Bytes())
		return hex.EncodeToString(v[:])
	}
	v := sha1.Sum(buf.Bytes())
	return hex.EncodeToString(v[:])
}

// Prove that recovery is recognizing this exact group, not an unrelated commit
// or a coincidentally absent file. Later unrelated commits are allowed.
func expiryCommitted(root, parent, msg string, files []string) (string, error) {
	ids, e := reviewGit(root, "log", "--format=%H", "--fixed-strings", "--grep="+msg, parent+"..HEAD")
	if e != nil {
		return "", e
	}
	for _, id := range strings.Fields(ids) {
		row, e := reviewGit(root, "show", "-s", "--format=%P%n%s", id)
		if e != nil {
			return "", e
		}
		if row != parent+"\n"+msg {
			continue
		}
		raw, e := expiryGit(root, "diff-tree", "--no-commit-id", "--name-status", "--no-renames", "-z", "-r", id)
		if e != nil {
			return "", e
		}
		fields := strings.Split(string(raw), "\x00")
		want := map[string]bool{}
		for _, f := range files {
			want[f] = true
		}
		if len(fields) != 2*len(want)+1 {
			continue
		}
		for i := 0; i < len(fields)-1; i += 2 {
			if fields[i] != "D" || !want[fields[i+1]] {
				break
			}
			delete(want, fields[i+1])
		}
		if len(want) == 0 {
			return id, nil
		}
	}
	return "", nil
}

// Bind a recovered commit's deleted preimages to the approved content hashes.
// Use batch mode, never one Git process per note or a body in diagnostics.
func verifyExpiryPreimages(root, parent string, items []expiryItem) error {
	var query bytes.Buffer
	for _, x := range items {
		if len(x.Protected) == 0 {
			fmt.Fprintf(&query, "%s:%s\x00", parent, x.File)
		}
	}
	command := exec.Command("git", "-C", root, "cat-file", "--batch", "-Z")
	command.Stdin = &query
	out, e := command.StdoutPipe()
	if e != nil {
		return e
	}
	if e = command.Start(); e != nil {
		return e
	}
	defer func() { out.Close(); command.Wait() }()
	r := bufio.NewReader(out)
	for _, x := range items {
		if len(x.Protected) > 0 {
			continue
		}
		header, e := r.ReadString(0)
		if e != nil {
			return e
		}
		f := strings.Fields(strings.TrimSuffix(header, "\x00"))
		if len(f) != 3 || f[1] != "blob" {
			return errors.New("invalid committed expiry preimage")
		}
		size, e := strconv.ParseInt(f[2], 10, 64)
		if e != nil || size < 0 {
			return errors.New("invalid blob length")
		}
		h := sha256.New()
		if _, e = io.CopyN(h, r, size); e != nil {
			return e
		}
		term, e := r.ReadByte()
		if e != nil || term != 0 || hex.EncodeToString(h.Sum(nil)) != x.Revision {
			return errors.New("committed preimage differs from approval")
		}
	}
	return nil
}

func applyExpiryGroup(c *cobra.Command, dir string, q expiryProposal) error {
	p := q.Plan
	root := p.Notebook
	top, e := reviewGit(root, "rev-parse", "--show-toplevel")
	if e != nil || top != root {
		return errors.New("expiry apply requires git notebook root")
	}
	head, e := reviewGit(root, "rev-parse", "HEAD")
	if e != nil {
		return e
	}
	frozen := map[string]bool{}
	var files []string
	for _, x := range p.Items {
		if frozen[x.ID] || filepath.Base(x.File) != x.File || !strings.HasSuffix(x.File, ".md") {
			return errors.New("invalid frozen entry")
		}
		frozen[x.ID] = true
		if len(x.Protected) == 0 {
			files = append(files, x.File)
		}
	}
	journal := filepath.Join(dir, "expiry.intent")
	receipt := filepath.Join(dir, "expiry.receipt")
	msg := "nn expiry " + p.Run + " " + q.Digest
	j := expiryIntent{}
	e = reviewRead(journal, &j)
	fresh := errors.Is(e, os.ErrNotExist)
	if e != nil && !fresh {
		return e
	}
	if fresh {
		j = expiryIntent{head, q.Digest}
	}
	if j.Digest != q.Digest || (!validReviewKey(j.Parent, 40) && !validReviewKey(j.Parent, 64)) {
		return errors.New("invalid expiry journal")
	}
	finish := func(outcome, detail string) error {
		rows := make([]reviewReceipt, 0, len(p.Items))
		for _, x := range p.Items {
			r := reviewReceipt{x.ID, "delete", outcome, detail}
			if len(x.Protected) > 0 {
				r = reviewReceipt{x.ID, "exclude", "protected", strings.Join(x.Protected, ",")}
			}
			rows = append(rows, r)
		}
		if e := reviewPublish(receipt, rows); e != nil {
			if !errors.Is(e, os.ErrExist) {
				return e
			}
			var saved []reviewReceipt
			if e = reviewRead(receipt, &saved); e != nil || !reflect.DeepEqual(rows, saved) {
				return errors.New("expiry receipt mismatch")
			}
		}
		if e := json.NewEncoder(outWriter(c)).Encode(rows); e != nil {
			return e
		}
		if outcome == "conflict" {
			return errors.New("expiry group conflict; fresh preview required")
		}
		return nil
	}
	if !fresh && head != j.Parent {
		id, e := expiryCommitted(root, j.Parent, msg, files)
		if e != nil {
			return e
		}
		if id != "" {
			if e = verifyExpiryPreimages(root, j.Parent, p.Items); e != nil {
				return e
			}
			return finish("applied", id)
		}
		return errors.New("HEAD changed after expiry intent; inspect before retry")
	}
	if _, err := os.Lstat(receipt); err == nil {
		if len(files) == 0 {
			return finish("applied", "")
		}
		return errors.New("expiry receipt already exists without matching commit; inspect and replan")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	notes, paths, revs, e := reviewInventoryMode(root, true)
	if e != nil {
		return e
	}
	trees := map[string]string{}
	if len(files) > 0 {
		b, e := expiryGit(root, append([]string{"ls-tree", "-z", j.Parent, "--"}, files...)...)
		if e != nil {
			return e
		}
		for _, row := range strings.Split(string(b), "\x00") {
			meta, name, ok := strings.Cut(row, "\t")
			v := strings.Fields(meta)
			if ok && len(v) == 3 && (v[0] == "100644" || v[0] == "100755") && v[1] == "blob" {
				trees[name] = v[2]
			}
		}
		staged, e := expiryGit(root, append([]string{"diff", "--cached", "--name-only", "-z", j.Parent, "--"}, files...)...)
		if e != nil {
			return e
		}
		if len(staged) > 0 {
			return finish("conflict", "target has staged changes")
		}
	}
	for _, x := range p.Items {
		if len(x.Protected) > 0 {
			continue
		}
		oid := trees[x.File]
		if oid == "" {
			return finish("conflict", "untracked or nonregular git preimage: "+x.ID)
		}
		path := filepath.Join(root, x.File)
		b, e := os.ReadFile(path)
		if !fresh && errors.Is(e, os.ErrNotExist) { // Reconstruct only a journaled missing preimage; recheck its original risks against today's surviving notes.
			b, e = expiryGit(root, "cat-file", "blob", oid)
			if e != nil {
				return e
			}
			if _, exists := paths[x.ID]; exists {
				return finish("conflict", "candidate moved: "+x.ID)
			}
			n, e := note.Parse(b)
			if e != nil || n.ID != x.ID {
				return errors.New("invalid git preimage")
			}
			notes = append(notes, n)
			paths[x.ID] = x.File
			revs[x.ID] = rawReviewHash(b)
		} else if e != nil {
			if errors.Is(e, os.ErrNotExist) {
				return finish("conflict", "missing candidate: "+x.ID)
			}
			return e
		}
		if rawReviewHash(b) != x.Revision || expiryBlob(b, len(oid) == 64) != oid {
			return finish("conflict", "changed or dirty candidate: "+x.ID)
		}
	}
	live := expiryProjection(root, p.Run, time.Now(), notes, paths, revs, frozen)
	if !reflect.DeepEqual(live, p) {
		return finish("conflict", "frozen membership, revision or incoming reference risk changed")
	}
	if len(files) == 0 {
		return finish("applied", "")
	}
	if fresh {
		status, e := expiryGit(root, append([]string{"status", "--porcelain=v1", "-z", "--"}, files...)...)
		if e != nil {
			return e
		}
		if len(status) != 0 {
			return finish("conflict", "target not clean")
		}
		if e = reviewPublish(journal, j); e != nil {
			return e
		}
	}
	for _, f := range files {
		if e = os.Remove(filepath.Join(root, f)); e != nil && (fresh || !errors.Is(e, os.ErrNotExist)) {
			return e
		}
	}
	if e = syncReviewDir(root); e != nil {
		return e
	}
	if _, e = reviewGit(root, append([]string{"commit", "--only", "-m", msg, "--"}, files...)...); e != nil {
		return e
	}
	id, e := expiryCommitted(root, j.Parent, msg, files)
	if e != nil {
		return e
	}
	if id == "" {
		return errors.New("could not verify expiry commit")
	}
	return finish("applied", id)
}
