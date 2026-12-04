package cmd

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
)

// Candidate files are immutable. Decisions are published once with link(2), so
// two reviewers cannot overwrite each other's reasons or expose partial JSON.
type reviewCandidate struct {
	ID, Revision, File string
	Buckets            []string
}
type reviewManifest struct {
	Notebook, Run string
	Buckets       []string
	Candidates    []reviewCandidate
}
type reviewDecision struct{ ID, Revision, Action, Reason string }

func reviewHash(v any) (string, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}
func reviewPublish(path string, v any) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".pending-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(v)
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
	if e = os.Link(f.Name(), path); e != nil {
		return e
	}
	return syncReviewDir(filepath.Dir(path))
}
func reviewRead(path string, v any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}

// Freeze exact file bytes, not just the projection represented by note.Note.
func reviewInventory(root string) ([]*note.Note, map[string]string, map[string]string, error) {
	return reviewInventoryMode(root, false)
}

func reviewInventoryMode(root string, strict bool) ([]*note.Note, map[string]string, map[string]string, error) {
	entries, e := os.ReadDir(root)
	if e != nil {
		return nil, nil, nil, e
	}
	files := map[string]string{}
	revs := map[string]string{}
	var notes []*note.Note
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, nil, nil, fmt.Errorf("nonregular file: %s", entry.Name())
		}
		b, e := os.ReadFile(filepath.Join(root, entry.Name()))
		if e != nil {
			return nil, nil, nil, e
		}
		n, e := note.Parse(b)
		if e != nil {
			if strict {
				return nil, nil, nil, fmt.Errorf("unreadable note %s", entry.Name())
			}
			continue
		}
		if _, ok := files[n.ID]; ok || n.ID == "" {
			return nil, nil, nil, fmt.Errorf("missing or duplicate note ID in %s", entry.Name())
		}
		notes = append(notes, n)
		files[n.ID] = entry.Name()
		revs[n.ID] = rawReviewHash(b)
	}
	return notes, files, revs, nil
}
func addReviewRuns(parent *cobra.Command, s *rootState) {
	var buckets []string
	start := &cobra.Command{Use: "start", Short: "Freeze weekly review candidates", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		root, e := filepath.EvalSymlinks(s.notebookDir)
		if e != nil {
			return e
		}
		root, e = filepath.Abs(root)
		if e != nil {
			return e
		}
		notes, files, revisions, e := reviewInventory(root)
		if e != nil {
			return e
		}
		inbound := map[string]bool{}
		for _, n := range notes {
			for _, l := range n.Links {
				inbound[l.TargetID] = true
			}
		}
		wanted := map[string]bool{}
		for _, b := range buckets {
			switch b {
			case "expired", "stale-draft", "orphan", "long":
				wanted[b] = true
			default:
				return fmt.Errorf("unknown bucket %q", b)
			}
		}
		now := time.Now()
		var salt [16]byte
		if _, e = rand.Read(salt[:]); e != nil {
			return e
		}
		m := reviewManifest{Notebook: root, Run: hex.EncodeToString(salt[:]), Candidates: []reviewCandidate{}}
		for b := range wanted {
			m.Buckets = append(m.Buckets, b)
		}
		sort.Strings(m.Buckets)
		for _, n := range notes {
			bs := []string{}
			for b := range wanted {
				if (b == "expired" && n.Expires != nil && n.Expires.Before(now)) || (b == "stale-draft" && n.Status == note.StatusDraft && now.Sub(n.Modified) > 14*24*time.Hour) || (b == "orphan" && !inbound[n.ID] && len(n.Links) == 0) || (b == "long" && len(n.Body) > atomicityThreshold) {
					bs = append(bs, b)
				}
			}
			if len(bs) == 0 {
				continue
			}
			sort.Strings(bs)
			m.Candidates = append(m.Candidates, reviewCandidate{n.ID, revisions[n.ID], files[n.ID], bs})
		}
		sort.Slice(m.Candidates, func(i, j int) bool { return m.Candidates[i].ID < m.Candidates[j].ID })
		dir := filepath.Join(nnConfigDir(), "review-runs", m.Run)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return e
		}
		if e = reviewPublish(filepath.Join(dir, "manifest.json"), m); e != nil {
			return e
		}
		return json.NewEncoder(outWriter(c)).Encode(m)
	}}
	start.Flags().StringSliceVar(&buckets, "bucket", []string{"expired", "stale-draft", "orphan", "long"}, "Selected buckets (repeatable)")
	parent.AddCommand(start, newReviewExchange(s), newReviewApply(s), newExpiryPreview(s), newExpiryAction(s, false), newExpiryAction(s, true))
	for _, op := range []string{"next", "packet", "status", "decide", "proposal", "approve"} {
		op := op
		use := op + " RUN"
		args := cobra.ExactArgs(1)
		if op == "decide" {
			use += " ID REVISION ACTION REASON"
			args = cobra.ExactArgs(5)
		}
		if op == "approve" {
			use += " DIGEST [ID...]"
			args = cobra.MinimumNArgs(2)
		}
		if op == "proposal" {
			use += " [ID...]"
			args = cobra.MinimumNArgs(1)
		}
		var requested string
		var maxNotes, maxBytes int
		cmd := &cobra.Command{Use: use, Args: args, RunE: func(c *cobra.Command, a []string) error {
			if _, e := hex.DecodeString(a[0]); len(a[0]) != 32 || e != nil {
				return errors.New("invalid run")
			}
			dir := filepath.Join(nnConfigDir(), "review-runs", a[0])
			var m reviewManifest
			if e := reviewRead(filepath.Join(dir, "manifest.json"), &m); e != nil {
				return e
			}
			root, e := filepath.EvalSymlinks(s.notebookDir)
			if e != nil {
				return e
			}
			root, e = filepath.Abs(root)
			if e != nil || root != m.Notebook || a[0] != m.Run {
				return errors.New("notebook/run mismatch")
			}
			if op == "packet" && (maxNotes < 1 || maxBytes < 1) {
				return errors.New("packet bounds must be positive")
			}
			items := []map[string]any{}
			bodyBytes := 0
			saved := false
			pending := []string{}
			decisions := []reviewDecision{}
			selected := map[string]bool{}
			selection := a[1:]
			approval := ""
			if op == "approve" {
				approval = a[1]
				selection = a[2:]
			}
			grouped := op == "proposal" || op == "approve"
			if grouped {
				for _, id := range selection {
					selected[id] = true
				}
			}
			for i, x := range m.Candidates {
				path := filepath.Join(dir, fmt.Sprintf("decision-%d.json", i))
				var d reviewDecision
				e := reviewRead(path, &d)
				if e == nil {
					if d.ID != x.ID || d.Revision != x.Revision {
						return errors.New("decision mismatch")
					}
					if !grouped || ((d.Action == "delete" || d.Action == "clear-expiry") && (len(selection) == 0 || selected[x.ID])) {
						decisions = append(decisions, d)
						delete(selected, x.ID)
					}
					continue
				}
				if !errors.Is(e, os.ErrNotExist) {
					return e
				}
				pending = append(pending, x.ID)
				if op != "packet" && op != "next" && (op != "decide" || x.ID != a[1]) {
					continue
				}
				if op == "packet" && c.Flags().Changed("id") && x.ID != requested {
					continue
				}
				n, e := readFrozenCandidate(root, x)
				if e != nil {
					return e
				}
				if op == "packet" {
					if !utf8.ValidString(n.Body) {
						return fmt.Errorf("invalid UTF-8 body: %s", x.ID)
					}
					size := len(n.Body)
					if len(items) > 0 && size > maxBytes-bodyBytes {
						break
					}
					items = append(items, map[string]any{"candidate": x, "body": n.Body})
					bodyBytes += size
					if len(items) == maxNotes || bodyBytes > maxBytes {
						break
					}
					continue
				}
				if op == "next" {
					return json.NewEncoder(outWriter(c)).Encode(map[string]any{"candidate": x, "body": n.Body})
				}
				d = reviewDecision{x.ID, a[2], a[3], a[4]}
				if err := validateReviewDecision(d, x); err != nil {
					return err
				}
				if e := reviewPublish(path, d); e != nil {
					return e
				}
				saved = true
				decisions = append(decisions, d)
				pending = pending[:len(pending)-1]
			}
			if op == "packet" {
				if c.Flags().Changed("id") && len(items) == 0 {
					return errors.New("not an undecided candidate")
				}
				packet := map[string]any{"run": m.Run, "notebook": root, "items": items, "body_bytes": bodyBytes, "oversize": bodyBytes > maxBytes}
				if c.Flags().Changed("id") {
					b := exchangeBytes(packet)
					if len(b) > exchangeLimit {
						return errors.New("candidate exceeds display limit; use review exchange for chunked delivery")
					}
					_, err := outWriter(c).Write(b)
					return err
				}
				return json.NewEncoder(outWriter(c)).Encode(packet)
			}
			if op == "decide" && !saved {
				return errors.New("not an undecided candidate")
			}
			if grouped {
				if len(selected) > 0 {
					return errors.New("selection contains no matching action")
				}
				plan := reviewPlan{root, m.Run, decisions}
				digest, e := reviewHash(plan)
				if e != nil {
					return e
				}
				if op == "approve" {
					if approval != digest {
						return errors.New("approval digest mismatch")
					}
					p := filepath.Join(dir, "approval-"+digest+".json")
					if err := reviewPublish(p, plan); err != nil && !errors.Is(err, os.ErrExist) {
						return err
					}
				}
				return json.NewEncoder(outWriter(c)).Encode(map[string]any{"plan": plan, "digest": digest})
			}
			status := map[string]any{"run": m.Run, "notebook": m.Notebook, "buckets": m.Buckets, "total": len(m.Candidates), "pending": pending, "decisions": decisions}
			if op == "status" || op == "decide" {
				entries, e := os.ReadDir(dir)
				if e != nil {
					return e
				}
				receipts := map[string]reviewReceipt{}
				var interrupted []string
				for _, entry := range entries {
					name := entry.Name()
					if !strings.HasPrefix(name, "apply-") {
						continue
					}
					switch filepath.Ext(name) {
					case ".receipt":
						var receipt reviewReceipt
						if e = reviewRead(filepath.Join(dir, name), &receipt); e != nil {
							return e
						}
						receipts[strings.TrimSuffix(name, ".receipt")] = receipt
					case ".intent":
						if _, e = os.Stat(filepath.Join(dir, strings.TrimSuffix(name, ".intent")+".receipt")); errors.Is(e, os.ErrNotExist) {
							interrupted = append(interrupted, name)
						} else if e != nil {
							return e
						}
					}
				}
				status["receipts"], status["interrupted"] = receipts, interrupted
				deferred := 0
				var outstanding []string
				done := map[string]bool{}
				var conflicts []string
				for _, rec := range receipts {
					if rec.Outcome == "applied" {
						done[rec.ID] = true
					}
				}
				for _, rec := range receipts {
					if rec.Outcome == "conflict" && !done[rec.ID] {
						conflicts = append(conflicts, rec.ID)
					}
				}
				for _, d := range decisions {
					if d.Action == "defer" {
						deferred++
					}
					if !done[d.ID] && (d.Action == "delete" || d.Action == "clear-expiry") {
						outstanding = append(outstanding, d.ID)
					}
				}
				state, msg := "triage_complete", "Triage finished. Report deferred follow-ups separately."
				var next []string
				if len(interrupted) > 0 {
					state, msg = "blocked", "Inspect interrupted entry: "+interrupted[0]
				} else if len(conflicts) > 0 {
					sort.Strings(conflicts)
					state, msg = "blocked", "Inspect conflict receipt for candidate: "+conflicts[0]
				} else if len(pending) > 0 {
					state, msg = "continue", fmt.Sprintf("%d notes remain. Fetch the next note now; no approval is needed to continue reading.", len(pending))
					next = []string{"nn", "review", "next", m.Run}
					for _, x := range m.Candidates {
						if x.ID == pending[0] {
							if filepath.Base(x.File) != x.File {
								return errors.New("invalid candidate path")
							}
							raw, err := os.ReadFile(filepath.Join(root, x.File))
							if err != nil || rawReviewHash(raw) != x.Revision {
								state, msg, next = "blocked", "Missing or changed frozen candidate: "+x.ID, nil
							}
							break
						}
					}
				} else if len(outstanding) > 0 {
					state, msg = "awaiting_approval", "Inspect proposed writes and any existing approval before applying. No action is authorized by this message."
					next = append([]string{"nn", "review", "proposal", m.Run}, outstanding...)
				}
				if len(next) > 0 {
					selector := s.notebook
					if selector == "" {
						selector = os.Getenv("NN_NOTEBOOK")
					}
					if selector != "" {
						next = append([]string{"nn", "--notebook", selector}, next[1:]...)
					}
				}
				status["progress"] = map[string]int{"total": len(m.Candidates), "decided": len(decisions), "pending": len(pending), "deferred": deferred}
				status["continuation"] = map[string]any{"state": state, "next_command": next, "message": msg}
				if op == "decide" {
					return json.NewEncoder(outWriter(c)).Encode(map[string]any{"run": m.Run, "progress": status["progress"], "continuation": status["continuation"]})
				}
			}
			return json.NewEncoder(outWriter(c)).Encode(status)
		}}
		if op == "packet" {
			cmd.Short = "Read a bounded prefix of pending whole notes"
			cmd.Flags().StringVar(&requested, "id", "", "Read exactly this pending candidate")
			cmd.Flags().IntVar(&maxNotes, "max-notes", 8, "Maximum notes per packet")
			cmd.Flags().IntVar(&maxBytes, "max-body-bytes", 32768, "UTF-8 body bytes; an oversized first body is returned alone")
		}
		parent.AddCommand(cmd)
	}
}
