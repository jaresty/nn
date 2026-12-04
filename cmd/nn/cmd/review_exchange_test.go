package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/jaresty/nn/internal/note"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExchangePrivateInputBoundary(t *testing.T) {
	const base = "{}\n[]\n"
	exact := "{}\n[]" + strings.Repeat(" ", exchangeInputLimit-len(base)) + "\n"
	for _, tc := range []struct {
		s  string
		ok bool
	}{{exact, true}, {exact + " ", false}, {base + "x", false}, {base + "\n", false}, {"{}\n[] garbage\n", false}, {"{}\nnull\n", false}, {"{}\n[]", false}} {
		_, _, e := readExchangeInput(strings.NewReader(tc.s))
		if (e == nil) != tc.ok {
			t.Fatalf("unexpected input disposition for %d bytes", len(tc.s))
		}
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
			ds := "[]"
			if len(args) > 2 {
				ds = args[2]
			}
			root.SetIn(strings.NewReader(args[1] + "\n" + ds + "\n"))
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
	rejectCuts := func(f frame, decisions ...string) {
		t.Helper()
		mid := len(f.Raw) / 2
		for _, cut := range []string{f.Raw[1:], f.Raw[:mid] + f.Raw[mid+1:], f.Raw[:len(f.Raw)-1], f.Raw + " ", "{}"} {
			bad := fetch(append([]string{f.Delivery, cut}, decisions...)...)
			if bad.Error == "" || bad.Saved != 0 {
				t.Fatal("clipped display accepted")
			}
		}
	}
	if bad := fetch(f.Delivery, f.Raw, encode([]reviewDecision{ds[1], ds[0]})); bad.Error == "" || bad.Saved != 0 {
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
	rejectCuts(f, encode(ds))
	if missing := fetch(f.Delivery, encode(ds)); missing.Error == "" || missing.Saved != 0 {
		t.Fatal("token-only submission")
	}
	if files, _ := filepath.Glob(filepath.Join(nnConfigDir(), "review-runs", m.Run, "decision-*.json")); len(files) != 0 {
		t.Fatal("clipped display wrote decisions")
	}
	bad := append([]reviewDecision{}, ds...)
	bad[1].ID = "b"
	if fetch(f.Delivery, f.Raw, encode(bad)).Error == "" {
		t.Fatal("undelivered accepted")
	}
	old := f
	f = fetch()
	if stale := fetch(old.Delivery, old.Raw, encode(ds)); stale.Error == "" || stale.Saved != 0 {
		t.Fatal("superseded frame accepted")
	}
	if f.Delivery == old.Delivery || len(f.Items) != 2 {
		t.Fatal("prevalidation partially saved")
	}
	p := filepath.Join(dir, m.Candidates[2].File)
	if e := os.WriteFile(p, []byte(before[p]+"changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if fetch(f.Delivery, f.Raw, encode(ds)).Error == "" {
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
	injected.SetOut(&interrupted)
	injected.SetIn(strings.NewReader(f.Raw + "\n" + encode(ds) + "\n"))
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
	next := fetch(f.Delivery, f.Raw, encode(ds))
	retry := fetch(f.Delivery, f.Raw, encode(ds))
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
		if mixed := fetch(next.Delivery, f.Raw); mixed.Error == "" || mixed.Saved != 0 {
			t.Fatal("cross-frame receipt accepted")
		}
		rebuilt.WriteString(ch.Body)
		if ch.End == ch.Total {
			break
		}
		if fetch(next.Delivery, next.Raw, encode([]reviewDecision{{"b", ch.Candidate.Revision, "delete", "prefix"}})).Error == "" {
			t.Fatal("prefix accepted")
		}
		f = next
		next = fetch(next.Delivery, next.Raw)
	}
	if rebuilt.String() != "\n"+body {
		t.Fatal("incomplete body")
	}
	rejectCuts(next, encode([]reviewDecision{{"b", m.Candidates[1].Revision, "delete", "fixture"}}))
	if fetch(next.Delivery, next.Raw, encode([]reviewDecision{{"b", m.Candidates[1].Revision, "delete", "fixture"}})).State != "triage_complete" {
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
