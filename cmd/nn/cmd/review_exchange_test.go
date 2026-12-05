package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExactReviewExchange(t *testing.T) {
	dir, call := setupNotebook(t)
	for _, id := range []string{"a", "b"} {
		n := newTestNoteForCLI(id, "private-title", note.TypeConcept)
		n.Body = strings.Repeat(id, 4000)
		writeNoteFile(t, dir, n)
	}
	raw, err := call("review", "start", "--bucket", "orphan")
	var m reviewManifest
	if err != nil || json.Unmarshal([]byte(raw), &m) != nil || len(m.Candidates) != 2 {
		t.Fatal("fixture")
	}
	a, b := m.Candidates[0], m.Candidates[1]
	backup := filepath.Join(t.TempDir(), "unavailable.md")
	if err := os.Rename(filepath.Join(dir, b.File), backup); err != nil {
		t.Fatal(err)
	}
	request := func(allowed, stdin string, args ...string) map[string]any {
		t.Helper()
		c := reviewExchangeUsing(&rootState{notebookDir: dir}, reviewPublish, func(root string, x reviewCandidate) (*note.Note, error) {
			if x.ID != allowed {
				t.Fatalf("unexpected body read: %s", x.ID)
			}
			return readFrozenCandidate(root, x)
		})
		var w bytes.Buffer
		c.SetOut(&w)
		c.SetIn(strings.NewReader(stdin))
		c.SetArgs(append([]string{m.Run}, args...))
		if err := c.Execute(); err != nil {
			t.Fatal(err)
		}
		var r map[string]any
		if json.Unmarshal(w.Bytes(), &r) != nil {
			t.Fatal("bad frame")
		}
		return r
	}
	meta := request("", "", "--next-meta")
	if len(meta) != 4 || meta["id"] != a.ID || meta["revision"] != a.Revision {
		t.Fatal(meta)
	}
	pin := []string{"--id", a.ID, "--revision", a.Revision}
	for _, bad := range [][]string{{"--id", a.ID}, {"--id", a.ID, "--revision", b.Revision}, append(append([]string{}, pin...), "--max-notes", "1")} {
		if request("", "", bad...)["error"] == nil {
			t.Fatal("accepted invalid pin")
		}
	}
	r := request(a.ID, "", pin...)
	token := ""
	for j := 0; ; j++ {
		ch, ok := r["chunk"].(map[string]any)
		if !ok || j > 20 {
			t.Fatal("missing or unbounded chunk")
		}
		token = r["delivery"].(string)
		if ch["end"] == ch["total"] {
			break
		}
		if request("", "[]\n", token)["error"] == nil {
			t.Fatal("unpinned continuation")
		}
		r = request(a.ID, "[]\n", append([]string{token}, pin...)...)
	}
	if request("", "[]\n", append([]string{token}, pin...)...)["error"] == nil {
		t.Fatal("final chunk advanced")
	}
	d, _ := json.Marshal([]reviewDecision{{a.ID, a.Revision, "keep", "private-reason"}})
	stdin := string(d) + "\n"
	receipt := request(a.ID, stdin, token, "--receipt-only")
	if receipt["state"] != "continue" || receipt["saved_prefix"] != float64(1) || len(receipt) != 2 {
		t.Fatal(receipt)
	}
	if request("", stdin, token, "--receipt-only")["error"] == nil {
		t.Fatal("accepted retired delivery")
	}
	meta = request("", "", "--next-meta")
	if len(meta) != 4 || meta["id"] != b.ID {
		t.Fatal(meta)
	}
	if request(b.ID, "", "--id", b.ID, "--revision", b.Revision)["error"] == nil {
		t.Fatal("missing frozen candidate accepted")
	}
	if err := os.Rename(backup, filepath.Join(dir, b.File)); err != nil {
		t.Fatal(err)
	}
	pin = []string{"--id", b.ID, "--revision", b.Revision}
	r = request(b.ID, "", pin...)
	for j := 0; ; j++ {
		ch, ok := r["chunk"].(map[string]any)
		if !ok || j > 20 {
			t.Fatal("missing final candidate chunk")
		}
		token = r["delivery"].(string)
		if ch["end"] == ch["total"] {
			break
		}
		r = request(b.ID, "[]\n", append([]string{token}, pin...)...)
	}
	d, _ = json.Marshal([]reviewDecision{{b.ID, b.Revision, "keep", "private-reason"}})
	receipt = request(b.ID, string(d)+"\n", token, "--receipt-only")
	if receipt["state"] != "triage_complete" || len(receipt) != 2 {
		t.Fatal(receipt)
	}
}

func TestExchangePrivateInputBoundary(t *testing.T) {
	const base = "[]\n"
	exact := "[]" + strings.Repeat(" ", exchangeInputLimit-len(base)) + "\n"
	for _, tc := range []struct {
		s  string
		ok bool
	}{{exact, true}, {exact + " ", false}, {base + "x", false}, {base + "\n", false}, {"{}\n[] garbage\n", false}, {"{}\nnull\n", false}, {"{}\n[]", false}} {
		_, e := readExchangeInput(strings.NewReader(tc.s))
		if (e == nil) != tc.ok {
			t.Fatalf("unexpected input disposition for %d bytes", len(tc.s))
		}
	}
}

func TestReviewExchangeLeavePending(t *testing.T) {
	dir, call := setupNotebook(t)
	for _, id := range []string{"a", "b", "c"} {
		n := newTestNoteForCLI(id, "synthetic", note.TypeConcept)
		n.Body = "ORDINARY"
		if id == "a" {
			n.Body = "BLOCKED-HEAD"
		}
		if id == "b" {
			n.Body = strings.Repeat("BLOCKED-LARGE", 500)
		}
		writeNoteFile(t, dir, n)
	}
	out, e := call("review", "start", "--bucket", "orphan")
	var m reviewManifest
	if e != nil || json.Unmarshal([]byte(out), &m) != nil {
		t.Fatal("manifest")
	}
	request := func(stdin string, args ...string) string {
		t.Helper()
		root := NewRootCmdForTest(filepath.Join(nnConfigDir(), "config.toml"))
		var w bytes.Buffer
		root.SetOut(&w)
		root.SetIn(strings.NewReader(stdin))
		root.SetArgs(append([]string{"review", "exchange", m.Run}, args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		return w.String()
	}
	out = request("", "--skip-id", "a", "--skip-id", "b")
	var f struct {
		Delivery string
		Items    []struct{ Candidate reviewCandidate }
	}
	if strings.Contains(out, "BLOCKED") || json.Unmarshal([]byte(out), &f) != nil || len(f.Items) != 1 || f.Items[0].Candidate.ID != "c" {
		t.Fatal("blocked body delivered", out)
	}
	d, _ := json.Marshal([]reviewDecision{{"c", f.Items[0].Candidate.Revision, "keep", "marker fixture"}})
	out = request(string(d)+"\n", f.Delivery, "--receipt-only")
	for _, r := range []string{out, request("")} {
		if !strings.Contains(r, `"state":"pending_skipped"`) || !strings.Contains(r, `"pending":2`) {
			t.Fatal("false completion", r)
		}
	}
	files, _ := filepath.Glob(filepath.Join(nnConfigDir(), "review-runs", m.Run, "decision-*.json"))
	if len(files) != 1 {
		t.Fatal("skip counted as decision")
	}
	out = request("", "--retry-skipped", "--skip-id", "a")
	var ch struct {
		Delivery string
		Chunk    struct{ Start, End, Total int }
	}
	if json.Unmarshal([]byte(out), &ch) != nil || ch.Chunk.Start != 0 || ch.Chunk.End <= 0 || ch.Chunk.End >= ch.Chunk.Total || strings.Contains(out, "BLOCKED-HEAD") {
		t.Fatal("chunk retry failed")
	}
	out = request("[]\n", ch.Delivery, "--skip-id", "b")
	if strings.Contains(out, "BLOCKED") || !strings.Contains(out, `"pending":2`) {
		t.Fatal("skip in-flight chunk failed", out)
	}
}

func TestReviewExchangeDisplayAndRetry(t *testing.T) {
	dir, exec := setupNotebook(t)
	body := strings.Repeat("界\n<&", 4200)
	before := map[string]string{}
	for _, id := range []string{"a", "b", "c"} {
		n := newTestNoteForCLI(id, "fixture", note.TypeConcept)
		n.Body = id
		if id == "b" {
			n.Body = body
		}
		writeNoteFile(t, dir, n)
	}
	call := func(args ...string) string {
		t.Helper()
		out, e := exec(append([]string{"--notebook", "test", "review"}, args...)...)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	var m reviewManifest
	if json.Unmarshal([]byte(call("start", "--bucket", "orphan")), &m) != nil || len(m.Candidates) != 3 {
		t.Fatal("manifest")
	}
	for _, x := range m.Candidates {
		p := filepath.Join(dir, x.File)
		b, _ := os.ReadFile(p)
		before[p] = string(b)
	}
	type item struct {
		Candidate reviewCandidate
		Body      string
	}
	type frame struct {
		Raw                    string `json:"-"`
		Delivery, State, Error string
		Items                  []item
		Chunk                  *struct {
			Candidate         reviewCandidate
			Start, End, Total int
			Digest, Body      string
		}
		Saved int `json:"saved_prefix"`
	}
	fetch := func(args ...string) frame {
		t.Helper()
		var out string
		if len(args) >= 2 {
			root := NewRootCmdForTest(filepath.Join(nnConfigDir(), "config.toml"))
			ds := args[1]
			root.SetIn(strings.NewReader(ds + "\n"))
			var w bytes.Buffer
			root.SetOut(&w)
			root.SetArgs([]string{"review", "exchange", m.Run, args[0]})
			if e := root.Execute(); e != nil {
				t.Fatal(e)
			}
			out = w.String()
		} else {
			out = call(append([]string{"exchange", m.Run}, args...)...)
		}
		var f frame
		if len(out) > exchangeLimit || !strings.HasSuffix(out, "\n") || strings.Count(out, "\n") != 1 || json.Unmarshal([]byte(out), &f) != nil {
			t.Fatal("bad display framing")
		}
		f.Raw = strings.TrimSuffix(out, "\n")
		return f
	}
	if out, e := exec("--notebook", "test", "review", "packet", m.Run, "--id", "b"); e == nil || len(out) > exchangeLimit || strings.Contains(out, "界") {
		t.Fatal("unsafe by-ID display")
	}
	f := fetch()
	if len(f.Items) != 2 || f.Items[0].Candidate.ID != "a" || f.Items[1].Candidate.ID != "c" {
		t.Fatal("ordinary notes first")
	}
	ds := []reviewDecision{}
	for _, it := range f.Items {
		ds = append(ds, reviewDecision{it.Candidate.ID, it.Candidate.Revision, "keep", "synthetic"})
	}
	encode := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	// Simulate a renderer checking its actual visible line, not a CLI receipt.
	checkDisplay := func(line string) bool {
		var f struct {
			Size string `json:"wire_bytes"`
			End  string `json:"z_end"`
		}
		return json.Unmarshal([]byte(line), &f) == nil && f.End == "end" && f.Size == fmt.Sprintf("%04d", len(line)+1)
	}
	rejectCuts := func(f frame) {
		t.Helper()
		if !checkDisplay(f.Raw) {
			t.Fatal("renderer rejected intact frame")
		}
		mid := len(f.Raw) / 2
		for _, cut := range []string{f.Raw[1:], f.Raw[:mid] + f.Raw[mid+1:], f.Raw[:len(f.Raw)-1]} {
			if checkDisplay(cut) {
				t.Fatal("renderer failed to detect clipping")
			}
		}
	}
	if bad := fetch(f.Delivery, encode([]reviewDecision{ds[1], ds[0]})); bad.Error == "" || bad.Saved != 0 {
		t.Fatal("out-of-order submission accepted")
	}
	mh, _ := reviewHash(m)
	legacy := reviewDelivery{Manifest: mh, Chunk: -1, Complete: []int{0, 2}}
	legacyID, _ := reviewHash(legacy)
	if e := reviewPublish(filepath.Join(nnConfigDir(), "review-runs", m.Run, "delivery-"+legacyID), legacy); e != nil {
		t.Fatal(e)
	}
	if bad := fetch(legacyID, encode(ds)); bad.Error == "" || bad.Saved != 0 {
		t.Fatal("unwitnessed legacy delivery accepted")
	}
	private := "PRIVATE-REASON-CANARY"
	for _, extra := range []string{private, "--" + private} {
		root := NewRootCmdForTest(filepath.Join(nnConfigDir(), "config.toml"))
		var output bytes.Buffer
		root.SetOut(&output)
		root.SetErr(&output)
		root.SetArgs([]string{"review", "exchange", m.Run, f.Delivery, f.Raw, extra})
		e := root.Execute()
		if strings.Contains(output.String(), private) || strings.Contains(output.String(), f.Raw) || strings.Contains(output.String(), "Usage:") || (e != nil && strings.Contains(e.Error(), private)) {
			t.Fatal("private arguments leaked to command diagnostics")
		}
	}
	pos := call("exchange", m.Run, f.Delivery, f.Raw, private)
	if strings.Contains(pos, private) || strings.Contains(pos, f.Raw) || !strings.Contains(pos, `"error"`) {
		t.Fatal("positional input accepted or disclosed")
	}
	rejectCuts(f)
	if files, _ := filepath.Glob(filepath.Join(nnConfigDir(), "review-runs", m.Run, "decision-*.json")); len(files) != 0 {
		t.Fatal("clipped display wrote decisions")
	}
	bad := append([]reviewDecision{}, ds...)
	bad[1].ID = "b"
	if fetch(f.Delivery, encode(bad)).Error == "" {
		t.Fatal("undelivered accepted")
	}
	old := f
	f = fetch()
	if stale := fetch(old.Delivery, encode(ds)); stale.Error == "" || stale.Saved != 0 {
		t.Fatal("superseded frame accepted")
	}
	if f.Delivery == old.Delivery || len(f.Items) != 2 {
		t.Fatal("prevalidation partially saved")
	}
	p := filepath.Join(dir, m.Candidates[2].File)
	if e := os.WriteFile(p, []byte(before[p]+"changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if fetch(f.Delivery, encode(ds)).Error == "" {
		t.Fatal("accepted stale revision")
	}
	if e := os.WriteFile(p, []byte(before[p]), 0600); e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"foreign", "a"} {
		out, e := exec("--notebook", "test", "review", "packet", m.Run, "--id", id)
		if id == "foreign" && e == nil || id == "a" && (e != nil || !strings.Contains(out, `"ID":"a"`)) {
			t.Fatal("pending ID lookup", id)
		}
	}
	injected := reviewExchangeWith(&rootState{notebookDir: dir}, func(path string, v any) error {
		if strings.HasSuffix(path, "decision-2.json") {
			return errors.New("fixture write failure")
		}
		return reviewPublish(path, v)
	})
	var interrupted bytes.Buffer
	if err := injected.Flags().Set("receipt-only", "true"); err != nil {
		t.Fatal(err)
	}
	injected.SetOut(&interrupted)
	injected.SetIn(strings.NewReader(encode(ds) + "\n"))
	if e := injected.RunE(injected, []string{m.Run, f.Delivery}); e != nil {
		t.Fatal(e)
	}
	var partial frame
	if json.Unmarshal(interrupted.Bytes(), &partial) != nil || partial.Saved != 1 || partial.Error == "" {
		t.Fatal("wrong partial progress", interrupted.String())
	}
	if _, e := exec("--notebook", "test", "review", "packet", m.Run, "--id", "a"); e == nil {
		t.Fatal("decided ID returned")
	}
	next := fetch(f.Delivery, encode(ds))
	retry := fetch(f.Delivery, encode(ds))
	if next.Saved != 2 || retry.Error == "" || retry.Saved != 0 {
		t.Fatal("partial-prefix retry")
	}
	var rebuilt strings.Builder
	digest := rawReviewHash([]byte("\n" + body))
	for j := 0; j < 200; j++ {
		ch := next.Chunk
		if ch == nil || ch.Start != rebuilt.Len() || ch.End != ch.Start+len(ch.Body) || ch.Candidate.Revision != m.Candidates[1].Revision || ch.Digest != digest {
			t.Fatal("chunk continuity")
		}
		rejectCuts(next)
		if stale := fetch(f.Delivery, "[]"); stale.Error == "" {
			t.Fatal("older delivery accepted")
		}
		rebuilt.WriteString(ch.Body)
		if ch.End == ch.Total {
			break
		}
		if fetch(next.Delivery, encode([]reviewDecision{{"b", ch.Candidate.Revision, "delete", "prefix"}})).Error == "" {
			t.Fatal("prefix accepted")
		}
		f = next
		next = fetch(next.Delivery, "[]")
	}
	if rebuilt.String() != "\n"+body {
		t.Fatal("incomplete body")
	}
	rejectCuts(next)
	if fetch(next.Delivery, encode([]reviewDecision{{"b", m.Candidates[1].Revision, "delete", "fixture"}})).State != "triage_complete" {
		t.Fatal("completion")
	}
	for p, want := range before {
		b, _ := os.ReadFile(p)
		if string(b) != want {
			t.Fatal("note changed")
		}
	}
	files, _ := os.ReadDir(filepath.Join(nnConfigDir(), "review-runs", m.Run))
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "approval") || strings.HasPrefix(f.Name(), "apply") {
			t.Fatal("implicit approval/apply")
		}
	}
}
