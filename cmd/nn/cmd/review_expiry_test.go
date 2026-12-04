package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpiryReportSelectionAndRisk(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	write := func(id, kind, status, extra, body string) {
		t.Helper()
		raw := fmt.Sprintf("---\nid: %s\ntitle: %s\ntype: %s\nstatus: %s\n%s\n---\n%s\n", id, id, kind, status, extra, body)
		if err := os.WriteFile(filepath.Join(root, id+".md"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	date := "expires: 2025-01-01T00:00:00Z"
	write("a", "observation", "draft", date, "- [ ] still open")
	write("b", "protocol", "draft", date, "")
	write("c", "observation", "permanent", date, "")
	write("d", "observation", "draft", date+"\ntags: [reminder]", "")
	write("e", "observation", "draft", "", "- [x] done")
	plan, err := buildExpiryPlan(root, "run", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Items) != 4 {
		t.Fatalf("got %d expired notes", len(plan.Items))
	}
	if !plan.Items[0].OpenTasks || len(plan.Items[0].Protected) != 0 {
		t.Fatal("open task must be reported, not excluded")
	}
	for i, reason := range []string{"protocol", "permanent", "reminder"} {
		if p := plan.Items[i+1].Protected; len(p) != 1 || p[0] != reason {
			t.Errorf("missing %s protection: %v", reason, p)
		}
	}
	again, err := buildExpiryPlan(root, "run", now)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := reviewHash(plan)
	b, _ := reviewHash(again)
	if a != b {
		t.Fatal("same evidence produced different digest")
	}
}
