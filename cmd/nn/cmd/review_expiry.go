package cmd

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/jaresty/nn/internal/note"
	"github.com/spf13/cobra"
)

type expirySource struct {
	ID       string
	Survives bool
	Edges    []string // Sorted fingerprints preserve changes and multiplicity within a source.
}
type expiryItem struct {
	ID, Revision, File string
	Protected          []string
	OpenTasks          bool
	Incoming           []expirySource
}
type expiryPlan struct {
	Notebook, Run, Policy, ReferenceFate string
	Items                                []expiryItem
}

func buildExpiryPlan(root, run string, now time.Time) (expiryPlan, error) {
	notes, files, revs, e := reviewInventoryMode(root, true)
	if e != nil {
		return expiryPlan{}, e
	}
	return expiryProjection(root, run, now, notes, files, revs, nil), nil
}

func expiryProjection(root, run string, now time.Time, notes []*note.Note, files, revs map[string]string, frozen map[string]bool) expiryPlan {
	p := expiryPlan{Notebook: root, Run: run, Policy: "expired-delete/v2", ReferenceFate: "No cascade. Surviving sources retain dangling references.", Items: []expiryItem{}}
	deleting := map[string]bool{}
	for _, n := range notes {
		if (frozen != nil && !frozen[n.ID]) || n.Expires == nil || !n.Expires.Before(now) {
			continue
		}
		x := expiryItem{ID: n.ID, Revision: revs[n.ID], File: files[n.ID], OpenTasks: !note.IsDone(n.Body)}
		if n.Type == note.TypeProtocol {
			x.Protected = append(x.Protected, "protocol")
		}
		if n.Status == note.StatusPermanent {
			x.Protected = append(x.Protected, "permanent")
		}
		if slices.Contains(n.Tags, "reminder") {
			x.Protected = append(x.Protected, "reminder")
		}
		deleting[n.ID] = len(x.Protected) == 0
		p.Items = append(p.Items, x)
	}
	incoming := map[string][]expirySource{}
	for _, n := range notes {
		edges := map[string][]string{}
		for _, l := range n.Links {
			if _, ok := deleting[l.TargetID]; ok {
				h, _ := reviewHash(l)
				edges[l.TargetID] = append(edges[l.TargetID], h)
			}
		}
		for id, hashes := range edges {
			sort.Strings(hashes)
			incoming[id] = append(incoming[id], expirySource{n.ID, !deleting[n.ID], hashes})
		}
	}
	for i, x := range p.Items {
		v := incoming[x.ID]
		sort.Slice(v, func(i, j int) bool { return v[i].ID < v[j].ID })
		p.Items[i].Incoming = v
	}
	sort.Slice(p.Items, func(i, j int) bool { return p.Items[i].ID < p.Items[j].ID })
	return p
}

func newExpiryPreview(s *rootState) *cobra.Command {
	return &cobra.Command{Use: "expiry-preview", Short: "Freeze a private expired-only deletion risk report (no mutation)", Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error {
		root, e := filepath.EvalSymlinks(s.notebookDir)
		if e != nil {
			return e
		}
		root, e = filepath.Abs(root)
		if e != nil {
			return e
		}
		var salt [16]byte
		if _, e = rand.Read(salt[:]); e != nil {
			return e
		}
		run := hex.EncodeToString(salt[:])
		p, e := buildExpiryPlan(root, run, time.Now())
		if e != nil {
			return e
		}
		digest, e := reviewHash(p)
		if e != nil {
			return e
		}
		dir := filepath.Join(nnConfigDir(), "review-runs", run)
		if e = os.MkdirAll(dir, 0700); e != nil {
			return e
		}
		proposal := map[string]any{"plan": p, "digest": digest}
		if e = reviewPublish(filepath.Join(dir, "expiry-preview.json"), proposal); e != nil {
			return e
		}
		return json.NewEncoder(outWriter(c)).Encode(proposal)
	}}
}
