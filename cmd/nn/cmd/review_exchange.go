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
	Manifest    string
	Complete    []int
	Chunk, Next int
	Digest      string
}

// The current cursor commits to the exact displayed JSON, excluding its transport LF.
// Neither bodies nor the unpredictable witness are persisted here.
type visibleCursor struct {
	Delivery, FrameHash string
	Prior               reviewDelivery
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

// Two LF-terminated lines and EOF: visible frame, then decision array ([] for continuation).
const exchangeInputLimit = 32768

func readExchangeInput(r io.Reader) ([]byte, []reviewDecision, error) {
	invalid := errors.New("expected bounded private stdin: frame LF, decision array LF, EOF")
	if f, ok := r.(*os.File); ok && isatty.IsTerminal(f.Fd()) {
		return nil, nil, errors.New("terminal input refused; redirect private stdin")
	}
	b, e := io.ReadAll(io.LimitReader(r, exchangeInputLimit+1))
	if e != nil || len(b) > exchangeInputLimit || !utf8.Valid(b) {
		return nil, nil, invalid
	}
	frame, rest, ok := bytes.Cut(b, []byte{'\n'})
	if !ok || len(frame) == 0 || len(frame) >= exchangeLimit {
		return nil, nil, invalid
	}
	line, tail, ok := bytes.Cut(rest, []byte{'\n'})
	var ds []reviewDecision
	if !ok || len(tail) != 0 || json.Unmarshal(line, &ds) != nil || ds == nil {
		return nil, nil, invalid
	}
	return frame, ds, nil
}

func reviewExchangeWith(s *rootState, publish func(string, any) error) *cobra.Command {
	var limit int
	c := &cobra.Command{Use: "exchange RUN [DELIVERY]", Short: "Fetch a review frame; with DELIVERY read exact frame LF and decisions JSON array LF from private redirected stdin (32768 bytes total)", RunE: func(c *cobra.Command, a []string) error {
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
		dir := filepath.Join(nnConfigDir(), "review-runs", a[0])
		var m reviewManifest
		root, e := filepath.EvalSymlinks(s.notebookDir)
		if e == nil {
			root, e = filepath.Abs(root)
		}
		if e != nil || reviewRead(filepath.Join(dir, "manifest.json"), &m) != nil || m.Notebook != root || m.Run != a[0] {
			return fail("notebook/run mismatch", -1)
		}
		var frame []byte
		var ds []reviewDecision
		if len(a) == 2 {
			if !hexKey(a[1], 64) {
				return fail("invalid delivery", -1)
			}
			frame, ds, e = readExchangeInput(c.InOrStdin())
			if e != nil {
				return fail(e.Error(), -1)
			}
		}
		locked := false
		err := withNotebookLock(dir, true, func() error {
			locked = true
			mh, _ := reviewHash(m)
			prior := reviewDelivery{Chunk: -1}
			if len(a) > 1 {
				var cursor visibleCursor
				if reviewRead(filepath.Join(dir, "visible-cursor.json"), &cursor) != nil || cursor.Delivery != a[1] || cursor.Prior.Manifest != mh || cursor.FrameHash != rawReviewHash(frame) {
					return fail("missing, altered or superseded visible frame; refetch without arguments", -1)
				}
				prior = cursor.Prior
			}
			positions := map[string]int{}
			for _, i := range prior.Complete {
				if i < 0 || i >= len(m.Candidates) {
					return fail("invalid delivery", -1)
				}
				positions[m.Candidates[i].ID] = i
			}
			decisionPath := func(i int) string { return filepath.Join(dir, fmt.Sprintf("decision-%d.json", i)) }
			check := func(d reviewDecision) (bool, bool) {
				i, ok := positions[d.ID]
				if !ok || validateReviewDecision(d, m.Candidates[i]) != nil {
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
				_, e = readFrozenCandidate(root, m.Candidates[i])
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
			var nonce [48]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return fail("cannot issue frame", -1)
			}
			token := hex.EncodeToString(nonce[:32])
			reply := map[string]any{"saved_prefix": saved, "items": items, "delivery": token, "z_end_witness": hex.EncodeToString(nonce[32:])} // encoding/json sorts keys; witness follows all content.
			oversize, blocked := -1, -1
			var big string
			for i, x := range m.Candidates {
				var d reviewDecision
				e := reviewRead(decisionPath(i), &d)
				if e == nil && validateReviewDecision(d, x) == nil {
					continue
				}
				if !errors.Is(e, os.ErrNotExist) {
					return fail("invalid decision record", i)
				}
				if prior.Chunk >= 0 && i != prior.Chunk {
					continue
				}
				n, e := readFrozenCandidate(root, x)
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
			wire := exchangeBytes(reply)
			if len(wire) > exchangeLimit {
				return fail("response exceeds display limit", -1)
			}
			if e := replaceVisibleCursor(dir, visibleCursor{token, rawReviewHash(wire[:len(wire)-1]), next}); e != nil {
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
	c.Flags().IntVar(&limit, "max-notes", 8, "Whole notes per packet (1-8)")
	return c
}
