package skills

import (
	"strings"
	"testing"
)

func readSkill(t *testing.T, name string) string {
	t.Helper()
	data, err := FS.ReadFile(name + "/SKILL.md")
	if err != nil {
		t.Fatalf("read %s/SKILL.md: %v", name, err)
	}
	return string(data)
}

func requireAll(t *testing.T, label, body string, phrases ...string) {
	t.Helper()
	for _, phrase := range phrases {
		if !strings.Contains(body, phrase) {
			t.Errorf("%s: expected %q; got no match", label, phrase)
		}
	}
}

// Assertion [P6]: nn-session-debrief --weekly delegates the sweep to nn-weekly-review and no longer holds the expired-sweep commands.
func TestDebriefWeeklyDelegatesToWeeklyReview(t *testing.T) {
	body := readSkill(t, "nn-session-debrief")
	requireAll(t, "Assertion [P6] debrief delegation", body, "nn-weekly-review")
	if strings.Contains(body, "nn list --expired --count") {
		t.Errorf("Assertion [P6] debrief delegation: expired-sweep command block still present in nn-session-debrief")
	}
}

// Group consent replaces both per-bucket confirmation and implicit auto mode.
func TestWeeklyReviewRequiresExactGroupConsent(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "Assertion [P2] autonomy modes", body, "--auto", "one approval of that exact group")
}

// A stopped run resumes from saved evidence, not a refreshed selector.
func TestWeeklyReviewExplainsStopsAndResume(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "Assertion [P3] loop stops", body,
		"nn review status RUN",
		"revision conflict",
		"budget exhaustion",
		"Stop on request",
	)
}

// Neither consent nor automation overrides a protected entry or backlink.
func TestWeeklyReviewExplainsGuards(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "Assertion [P4] guards", body,
		"Protected notes", "tasks", "reminder",
		"protocol",
		"permanent",
		"does not cascade deletes",
	)
}

// A receipt distinguishes verified commits from conflicts and residual work.
func TestWeeklyReviewEndsWithReceipt(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "Assertion [P5] receipt", body,
		"## Receipt",
		"before and after counts",
		"applied IDs and commit IDs",
		"residual",
	)
}

func TestWeeklyReviewDisclosureScope(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "ordinary reading", body, "authorized reviewer (human or LLM)", "read and display full notes privately", "including security-related material", "do not invent a never-display exclusion, require per-note clearance, or pause the review")
	requireAll(t, "restricted display", body, "optional tool for an expressly requested display scope", "If the user supersedes a restriction, follow the new instruction for that scope only")
	requireAll(t, "disclosure and consent", body, "Do not quote secrets or reproduce sensitive procedures in decisions or reports", "Do not forward note content externally without explicit permission", "not approval to apply")
	requireAll(t, "pending exclusions", body, "Technical skips remain pending", "Never retry a user-excluded ID without explicit permission", "repeat every still-excluded ID in the same call")
	if strings.Contains(body, "where clearance is limited or unknown") {
		t.Error("unknown clearance alone must not trigger pinned review")
	}
}

func TestWeeklyReviewExchangeInstructions(t *testing.T) {
	requireAll(t, "model workflow", readSkill(t, "nn-weekly-review"), "nn review exchange RUN DELIVERY", "only a single-line JSON array and LF", "not proof of perception", "pending_skipped", "--skip-id ID", "wire_bytes", "shell history", "Interactive terminal stdin is refused", "Never classify a prefix", "retried at the end", "not recorded as semantic defer", "Continue across packets", "historical evidence", "defensive constraints", "saved_prefix", "one approval of that exact group")
}

func TestWeeklyReviewUsesStdinWithoutAnotherPrompt(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "same-session review", body, "Use redirected stdin by default", "session’s file-writing tool", "Do not ask for separate transcript consent", "does not prevent this session from retaining tool inputs and outputs")
	if strings.Contains(body, "Use only an approved private review surface") {
		t.Error("same-session review must not require separate surface approval")
	}
}

func TestWeeklyReviewJudgesSafeReuseFromFrozenNote(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	requireAll(t, "safe reuse", body,
		"`keep` when the frozen note itself", "`defer` when safe reuse depends on context or a correction found only in your rationale", "name the specific correction",
		"Historical and uncertain claims can be useful as qualified", "no quota for either decision",
		"The June 2025 review selected mapping A", "Mapping A is current",
	)
	if strings.Contains(body, "defer uncertain cases") {
		t.Error("uncertainty alone must not require defer")
	}
}

func TestWeeklyReviewRequiresContributionBeforeSafeReuse(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	first := strings.Index(body, "What would be lost")
	second := strings.Index(body, "`keep` when the frozen note itself")
	if first < 0 || second <= first {
		t.Fatal("ask what would be lost before judging safe reuse")
	}
	requireAll(t, "ordinary triage", body, "qualified observation", "counterexample", "meaningful relationship", "canonical note or source", "existing link count", "Standalone", "Extract or merge", "Project-only provenance", "Redundant or expired", "no unique content or provenance", "small sample of prior keeps", "do not modify earlier decisions")
}

func TestWeeklyReviewUsesGuardedApply(t *testing.T) {
	requireAll(t, "resumable review", readSkill(t, "nn-weekly-review"), "nn review next RUN", "nn review status RUN", "nn review decide RUN ID REVISION ACTION REASON", "nn review approve RUN DIGEST [ID...]", "nn review apply RUN DIGEST", "Do not invoke ordinary delete/update")
}

// Assertion [P1]: the skill description leads with "Use when", matching the routing convention enforced for every skill.
func TestWeeklyReviewDescriptionLeadsWithUseWhen(t *testing.T) {
	body := readSkill(t, "nn-weekly-review")
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "description:") {
			if !strings.Contains(line, "Use when") {
				t.Errorf("Assertion [P1] description: does not lead with 'Use when': %q", line)
			}
			return
		}
	}
	t.Errorf("Assertion [P1] description: no description: line in frontmatter")
}
