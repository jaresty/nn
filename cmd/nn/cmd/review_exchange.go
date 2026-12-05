package cmd

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mattn/go-isatty"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
)

func readFrozenCandidate(root string, x reviewCandidate) (*note.Note, error) {
	if filepath.Base(x.File) != x.File {
		return nil, errors.New("invalid candidate path")
	}
	path := filepath.Join(root, x.File)
	fi, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("nonregular candidate path")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	n, e := note.Parse(b)
	if e != nil || n.ID != x.ID || rawReviewHash(b) != x.Revision {
		return nil, fmt.Errorf("changed revision: %s", x.ID)
	}
	return n, nil
}
func validateReviewDecision(d reviewDecision, x reviewCandidate) error {
	switch d.Action {
	case "keep", "defer", "clear-expiry", "delete":
	default:
		return errors.New("invalid action")
	}
	if d.ID != x.ID || d.Revision != x.Revision || strings.TrimSpace(d.Reason) == "" {
		return errors.New("reason and matching revision required")
	}
	return nil
}

// Delivery files contain only manifest positions and continuation coordinates, never bodies or decisions.
type reviewDelivery struct {
	Pinned      bool `json:",omitempty"`
	Manifest    string
	Complete    []int
	Chunk, Next int
	Digest      string
	Skipped     []int
}

// A delivery scopes decisions; it does not attest display or perception.
type visibleCursor struct {
	Delivery string
	Version  int
	Prior    reviewDelivery
}

const exchangeLimit = 2048

func replaceVisibleCursor(dir string, state visibleCursor) error {
	f, e := os.CreateTemp(dir, ".visible-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(state)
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
	if e = os.Rename(f.Name(), filepath.Join(dir, "visible-cursor.json")); e != nil {
		return e
	}
	return syncReviewDir(dir)
}

func exchangeBytes(v any) []byte {
	b, e := json.Marshal(v)
	if e != nil {
		panic(e)
	}
	return append(b, '\n')
}
func hexKey(k string, n int) bool                   { _, e := hex.DecodeString(k); return len(k) == n && e == nil }
func newReviewExchange(s *rootState) *cobra.Command { return reviewExchangeWith(s, reviewPublish) }

// One decision array and LF, then EOF ([] for chunk continuation).
const exchangeInputLimit = 32768

func readExchangeInput(r io.Reader) ([]reviewDecision, error) {
	invalid := errors.New("expected bounded private stdin: decision array LF, EOF")
	if f, ok := r.(*os.File); ok && isatty.IsTerminal(f.Fd()) {
		return nil, errors.New("terminal input refused; redirect private stdin")
	}
	b, e := io.ReadAll(io.LimitReader(r, exchangeInputLimit+1))
	if e != nil || len(b) > exchangeInputLimit || !utf8.Valid(b) {
		return nil, invalid
	}
	line, tail, ok := bytes.Cut(b, []byte{'\n'})
	var ds []reviewDecision
	if !ok || len(tail) != 0 || json.Unmarshal(line, &ds) != nil || ds == nil {
		return nil, invalid
	}
	return ds, nil
}

func reviewExchangeWith(s *rootState, publish func(string, any) error) *cobra.Command {
	return reviewExchangeUsing(s, publish, readFrozenCandidate)
}

func reviewExchangeUsing(s *rootState, publish func(string, any) error, readCandidate func(string, reviewCandidate) (*note.Note, error)) *cobra.Command {
	var limit int
	var skipIDs []string
	var retrySkipped, receipt, discover bool
	var id, revision string
	c := &cobra.Command{Use: "exchange RUN [DELIVERY]", Short: "Fetch a frozen packet; with DELIVERY submit only individual decisions as JSON array LF on redirected stdin (32768 bytes total). Submission states review, not proof of visibility.", RunE: func(c *cobra.Command, a []string) error {
		saved := 0
		emit := func(v any) error {
			b := exchangeBytes(v)
			if len(b) > exchangeLimit {
				b = exchangeBytes(map[string]any{"error": "response exceeds display limit", "saved_prefix": saved})
			}
			_, e := outWriter(c).Write(b)
			return e
		}
		fail := func(msg string, i int) error {
			return emit(map[string]any{"error": msg, "index": i, "saved_prefix": saved})
		}
		if len(a) < 1 || len(a) > 2 || !hexKey(a[0], 32) || limit < 1 || limit > 8 {
			return fail("invalid request", -1)
		}
		flags := c.Flags()
		pin := flags.Changed("id") || flags.Changed("revision")
		safe := pin || flags.Changed("receipt-only") || flags.Changed("next-meta")
		if safe && (flags.Changed("max-notes") || flags.Changed("retry-skipped") || flags.Changed("skip-id") ||
			flags.Changed("receipt-only") && (!receipt || pin || discover || len(a) != 2) ||
			flags.Changed("next-meta") && (!discover || pin || receipt || len(a) != 1) ||
			pin && (id == "" || revision == "")) {
			return fail("incompatible safe exchange options", -1)
		}
		dir := filepath.Join(nnConfigDir(), "review-runs", a[0])
		var m reviewManifest
		root, e := filepath.EvalSymlinks(s.notebookDir)
		if e == nil {
			root, e = filepath.Abs(root)
		}
		if e != nil || reviewRead(filepath.Join(dir, "manifest.json"), &m) != nil || m.Notebook != root || m.Run != a[0] {
			return fail("notebook/run mismatch", -1)
		}
		var ds []reviewDecision
		if len(a) == 2 {
			if !hexKey(a[1], 64) {
				return fail("invalid delivery", -1)
			}
			ds, e = readExchangeInput(c.InOrStdin())
			if e != nil {
				return fail(e.Error(), -1)
			}
		}
		if receipt && len(ds) == 0 {
			return fail("receipt requires submitted decisions", -1)
		}
		locked := false
		err := withNotebookLock(dir, true, func() error {
			locked = true
			mh, _ := reviewHash(m)
			prior := reviewDelivery{Chunk: -1}
			var cursor visibleCursor
			ce := reviewRead(filepath.Join(dir, "visible-cursor.json"), &cursor)
			if ce != nil && !errors.Is(ce, os.ErrNotExist) {
				return fail("cannot read run cursor", -1)
			}
			if ce == nil && cursor.Prior.Manifest != "" && cursor.Prior.Manifest != mh {
				return fail("cursor manifest mismatch", -1)
			}
			if len(a) > 1 {
				if ce != nil || cursor.Version != 2 || cursor.Delivery != a[1] || cursor.Prior.Manifest != mh {
					return fail("missing, altered or superseded visible frame", -1)
				}
				prior = cursor.Prior
			}
			// Resolve exclusions against metadata before any body read or decision write.
			skipped := map[int]bool{}
			if !retrySkipped {
				for _, i := range cursor.Prior.Skipped {
					if i < 0 || i >= len(m.Candidates) {
						return fail("invalid skip cursor", -1)
					}
					skipped[i] = true
				}
			}
			ids := map[string]int{}
			for i, x := range m.Candidates {
				ids[x.ID] = i
			}
			for _, id := range skipIDs {
				i, ok := ids[id]
				if !ok {
					return fail("unknown skip ID", -1)
				}
				skipped[i] = true
			}
			if skipped[prior.Chunk] {
				prior.Chunk = -1
			}
			positions := map[string]int{}
			for _, i := range prior.Complete {
				if i < 0 || i >= len(m.Candidates) {
					return fail("invalid delivery", -1)
				}
				positions[m.Candidates[i].ID] = i
			}
			pinnedIndex := -1
			if pin {
				i, ok := ids[id]
				if !ok || skipped[i] || m.Candidates[i].Revision != revision || len(ds) != 0 || len(a) == 2 && (!prior.Pinned || prior.Chunk != i) {
					return fail("pin mismatch or invalid continuation", -1)
				}
				pinnedIndex = i
			} else if prior.Pinned && !receipt {
				return fail("pinned delivery requires exact continuation or receipt", -1)
			}
			decisionPath := func(i int) string { return filepath.Join(dir, fmt.Sprintf("decision-%d.json", i)) }
			check := func(d reviewDecision) (bool, bool) {
				i, ok := positions[d.ID]
				if !ok || skipped[i] || validateReviewDecision(d, m.Candidates[i]) != nil {
					return false, false
				}
				var old reviewDecision
				e := reviewRead(decisionPath(i), &old)
				if e == nil {
					return old == d, true
				}
				if !errors.Is(e, os.ErrNotExist) {
					return false, false
				}
				_, e = readCandidate(root, m.Candidates[i])
				return e == nil, false
			}
			lastPosition := -1 // manifest and packet order coincide; subsets retain delivery order.
			for j, d := range ds {
				ok, _ := check(d)
				if !ok || positions[d.ID] <= lastPosition {
					return fail("invalid, changed or conflicting entry", j)
				}
				lastPosition = positions[d.ID]
			}
			for j, d := range ds {
				ok, exists := check(d)
				if !ok {
					return fail("entry changed during save", j)
				}
				if !exists && publish(decisionPath(positions[d.ID]), d) != nil {
					ok, exists = check(d)
					if !ok || !exists {
						return fail("publication failed; retry identical request", j)
					}
				}
				saved++
			}
			next := reviewDelivery{Manifest: mh, Chunk: -1}
			items := []map[string]any{}
			for i := range m.Candidates {
				if skipped[i] {
					next.Skipped = append(next.Skipped, i)
				}
			}
			if receipt || discover {
				result := map[string]any{"state": "triage_complete", "saved_prefix": saved}
				pending := 0
				for i, x := range m.Candidates {
					// Use the same completion criterion as ordinary exchange, without opening candidate files.
					var d reviewDecision
					err := reviewRead(decisionPath(i), &d)
					if err == nil && validateReviewDecision(d, x) == nil {
						continue
					}
					if !errors.Is(err, os.ErrNotExist) {
						return fail("invalid decision record", i)
					}
					if skipped[i] {
						pending++
						continue
					}
					result["state"] = "continue"
					if discover {
						result["id"], result["revision"] = x.ID, x.Revision
					}
					break
				}
				if result["state"] == "triage_complete" && pending > 0 {
					result["state"], result["pending"] = "pending_skipped", pending
				}
				if receipt {
					if err := replaceVisibleCursor(dir, visibleCursor{Version: 2, Prior: next}); err != nil {
						return fail("cannot retire frame", -1)
					}
				}
				return emit(result)
			}
			next.Pinned = pin
			skippedPending := 0
			var nonce [32]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return fail("cannot issue frame", -1)
			}
			token := hex.EncodeToString(nonce[:32])
			reply := map[string]any{"saved_prefix": saved, "items": items, "delivery": token, "wire_bytes": "0000", "z_end": "end"} // Fixed width includes the transport LF in the byte count.
			oversize, blocked := -1, -1
			var big string
			candidates := m.Candidates
			if pin {
				candidates = candidates[pinnedIndex : pinnedIndex+1]
			}
			for i, x := range candidates {
				if pin {
					i = pinnedIndex
				}
				var d reviewDecision
				e := reviewRead(decisionPath(i), &d)
				if e == nil && validateReviewDecision(d, x) == nil {
					if pin {
						return fail("pinned candidate already decided", i)
					}
					continue
				}
				if !errors.Is(e, os.ErrNotExist) {
					return fail("invalid decision record", i)
				}
				if skipped[i] {
					skippedPending++
					continue
				}
				if prior.Chunk >= 0 && i != prior.Chunk {
					continue
				}
				n, e := readCandidate(root, x)
				if e != nil || !utf8.ValidString(n.Body) {
					if blocked < 0 {
						blocked = i
					}
					continue
				}
				item := map[string]any{"candidate": x, "body": n.Body}
				trial := append(items, item)
				reply["items"] = trial
				if len(exchangeBytes(reply)) <= exchangeLimit {
					items = trial
					next.Complete = append(next.Complete, i)
					if len(items) == limit {
						break
					}
					continue
				}
				reply["items"] = []map[string]any{item}
				if len(exchangeBytes(reply)) <= exchangeLimit {
					break
				}
				if oversize < 0 {
					// If even one rune cannot fit, hold this technical exception until other candidates finish.
					_, width := utf8.DecodeRuneInString(n.Body)
					reply["items"] = items
					reply["chunk"] = map[string]any{"candidate": x, "digest": strings.Repeat("0", 64), "start": 0, "end": width, "total": len(n.Body), "body": n.Body[:width]}
					fits := len(exchangeBytes(reply)) <= exchangeLimit
					delete(reply, "chunk")
					if !fits {
						if blocked < 0 {
							blocked = i
						}
						continue
					}
					oversize, big = i, n.Body
				}
			}
			reply["items"] = items
			if len(items) == 0 {
				if oversize < 0 {
					if prior.Chunk >= 0 || blocked >= 0 {
						return fail("frozen candidate unavailable", blocked)
					}
					if skippedPending > 0 {
						if err := replaceVisibleCursor(dir, visibleCursor{Version: 2, Prior: next}); err != nil {
							return fail("cannot retain pending exclusions", -1)
						}
						return emit(map[string]any{"state": "pending_skipped", "pending": skippedPending, "saved_prefix": saved})
					}
					if err := replaceVisibleCursor(dir, visibleCursor{}); err != nil {
						return fail("cannot retire frame", -1)
					}
					return emit(map[string]any{"state": "triage_complete", "saved_prefix": saved})
				}
				x := m.Candidates[oversize]
				digest := rawReviewHash([]byte(big))
				start := 0
				if prior.Chunk >= 0 {
					start = prior.Next
					if prior.Digest != digest || start <= 0 || start >= len(big) {
						return fail("chunk mismatch", oversize)
					}
				}
				end := start + exchangeLimit
				if end > len(big) {
					end = len(big)
				}
				for {
					for end < len(big) && end > start && !utf8.RuneStart(big[end]) {
						end--
					}
					if end <= start {
						return fail("candidate metadata exceeds display limit", oversize)
					}
					reply["chunk"] = map[string]any{"candidate": x, "digest": digest, "start": start, "end": end, "total": len(big), "body": big[start:end]}
					if len(exchangeBytes(reply)) <= exchangeLimit {
						break
					}
					_, width := utf8.DecodeRuneInString(big[start:])
					if end-start <= width {
						return fail("candidate metadata exceeds display limit", oversize)
					}
					end = start + max(width, (end-start)/2)
				}
				if end == len(big) {
					next.Complete = []int{oversize}
				} else {
					next.Chunk, next.Next, next.Digest = oversize, end, digest
				}
			}
			reply["wire_bytes"] = fmt.Sprintf("%04d", len(exchangeBytes(reply)))
			wire := exchangeBytes(reply)
			if len(wire) > exchangeLimit {
				return fail("response exceeds display limit", -1)
			}
			if e := replaceVisibleCursor(dir, visibleCursor{Delivery: token, Version: 2, Prior: next}); e != nil {
				return fail("cannot publish visible frame", -1)
			}
			_, e := outWriter(c).Write(wire)
			return e
		})
		if !locked {
			return fail("review run is busy or unavailable", -1)
		}
		return err
	}}
	// Cobra's default parse errors echo the offending argument, which can be arbitrarily large.
	c.SetFlagErrorFunc(func(cmd *cobra.Command, _ error) error {
		cmd.SilenceUsage = true
		cmd.Root().SilenceUsage = true
		return errors.New("invalid exchange flag")
	})
	c.Flags().BoolVar(&receipt, "receipt-only", false, "Submit decisions without fetching a packet")
	c.Flags().BoolVar(&discover, "next-meta", false, "Return only the next eligible ID and frozen revision")
	c.Flags().StringVar(&id, "id", "", "Display only this independently cleared frozen ID (requires --revision)")
	c.Flags().StringVar(&revision, "revision", "", "Expected frozen revision for --id")
	c.Flags().StringArrayVar(&skipIDs, "skip-id", nil, "Leave this frozen ID pending and exclude its body from future packets (repeatable)")
	c.Flags().BoolVar(&retrySkipped, "retry-skipped", false, "Clear saved exclusions and reconsider skipped pending candidates")
	c.Flags().IntVar(&limit, "max-notes", 8, "Whole notes per packet (1-8)")
	return c
}
