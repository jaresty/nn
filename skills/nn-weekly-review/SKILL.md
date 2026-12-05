---
name: nn-weekly-review
description: Use when reviewing expired notes, stale drafts, orphans or long notes and resuming a notebook cleanup.
---

# Weekly review

### Expiry-only deletion

Use `nn review expiry-preview` for date expiry, without per-note semantic decisions. Inspect the entire proposal before asking for approval: notebook, run, digest, every candidate revision, exclusions, open-task flags and incoming source IDs (including whether each source survives). Unexpired notes are out of scope. Permanent, protocol and reminder notes are excluded even after expiry. Only this path allows deletion despite **disclosed** tasks and incoming links. Surviving referrers are not rewritten: their links will dangle. Search or cleanup alone is not material use and never calls for promotion.

After one explicit approval of this exact group, run `nn review expiry-approve RUN DIGEST`, then `nn review expiry-apply RUN DIGEST`. Approval alone deletes nothing. No subsets or substitutions: a changed frozen note or changed risk blocks the whole group. Unrelated fresh arrivals belong to a new preview. The receipt classifies protected and applied entries (or group conflicts). On interruption inspect `expiry.intent`, `expiry.receipt` and Git status; retry the **same digest**. Do not use ordinary deletion as a fallback. Run files are private under the nn config directory in `review-runs/RUN/`.

### Choose the display mode

LLMs manage the notebook. In a requested review, the authorized reviewer (human or LLM) may read and display full notes privately in that session, including security-related material. Use ordinary review by default. Sensitivity or uncertainty about a topic is not a user restriction: do not invent a never-display exclusion, require per-note clearance, or pause the review on that basis.

Honor any explicit user restriction while it is active. If the user supersedes a restriction, follow the new instruction for that scope only; keep other active restrictions in force. Permission to read is not approval to apply a proposal.

Private reading is distinct from quoting or sharing. Do not quote secrets or reproduce sensitive procedures in decisions or reports; describe the finding without those details. Do not forward note content externally without explicit permission.

### Restricted display: opt in one frozen candidate at a time

Pinned display is an optional tool for an expressly requested display scope, not an automatic response to a note's subject. When using that mode, do **not** fetch an ordinary packet, including with `--max-notes 1`. Use `nn review exchange RUN --next-meta` to discover only the next eligible ID and frozen revision. Discovery is not clearance. Stop until that exact pair is independently cleared for the intended display; this procedure does not clear any live note.

1. Display only the cleared pair: `nn review exchange RUN --id ID --revision REV`. Verify the complete frame as described below. If chunked, send `[]` plus LF via private redirected stdin to `nn review exchange RUN DELIVERY --id ID --revision REV`, using each latest delivery and repeating the same pin until the final chunk. Never continue a final chunk to find out what comes next.
2. Submit the validated decision array plus LF via private redirected stdin to `nn review exchange RUN DELIVERY --receipt-only`. Check `saved_prefix` and errors; on partial publication retry the identical receipt request. A successful receipt retires its delivery and contains no successor body.
3. `continue` means more eligible metadata exists, not permission to display it. Repeat discovery and obtain separate clearance. `pending_skipped` leaves exclusions pending; `triage_complete` ends triage. Stop on mismatches or unexpected responses; do not recover by fetching an unpinned frame. Do not mix these modes with ordinary packet size, skip or retry flags.

### Ordinary review

`nn review` remains the health report. To work through a cohort, run `nn review start --bucket expired` (repeat `--bucket` for a union; available buckets: expired, stale-draft, orphan, long). Save the notebook, run ID, and initial counts. Do not start a new run merely because a conversation ended. New matches belong to a later run.

Fetch the frozen packet once with `nn review exchange RUN`. If an ID must not be shown, pass `--skip-id ID` **on the first fetch**, before reading its body. Supply all known exclusions, including oversized candidates. Use `--max-notes N` for the remaining budget.

**Check the displayed packet, not cached stdout.** Expect one intact JSON line, at most 2048 UTF-8 bytes including LF, with `z_end: "end"`. At a renderer that exposes exact text, reject invalid JSON, a `wire_bytes` mismatch (count UTF-8 bytes including the final LF), truncation/spill indicators, ellipses inserted by the tool, and incomplete or discontinuous chunks. Inspect the actual displayed content. A valid length and ending do not rule out equal-length replacement or clipping after validation. If visibility is uncertain, do not submit decisions based on that display or fetch a spill file. Leave the affected IDs pending. If unsure which IDs were affected, stop or restart a bounded fetch with all known blocked IDs excluded. Never bypass this with legacy decide.

For a Pi Bash tool result `r`, this display-only check can run before relaying the line. It never constructs a submission or stores any result. `wire_bytes` includes the LF; do not trim, reserialize, or fetch a spill path to make a check pass. Terminal/error objects have no delivery or bodies and should be handled separately.

```js
if (r.exit_code || r.truncated || r.full_output_path) throw Error("incomplete review output");
const line = r.output;
const p = JSON.parse(line);
if (!/^[0-9a-f]{64}$/.test(p.delivery) || !line.endsWith("\n") || p.z_end !== "end" ||
    String(unescape(encodeURIComponent(line)).length).padStart(4, "0") !== p.wire_bytes)
  throw Error("incomplete review packet");
text(line); // still inspect what is actually displayed after this step
```

Submit `nn review exchange RUN DELIVERY` with **only a single-line JSON array and LF** on bounded redirected stdin (32768 bytes including LF), then EOF. Each entry is a literal reviewer judgment: `[{"ID":"…","Revision":"…","Action":"keep","Reason":"specific contribution and safe reuse"}]`. Use displayed order. Never echo note bodies or use a cache to fill IDs, revisions, judgments or reasons. Use redirected stdin by default. Interactive terminal stdin is refused. Keep private text out of process arguments and shell history. If stdin is not exposed by the runner, a private temporary file created by the session’s file-writing tool may carry just the array; redirect it and remove it afterwards. A submission is the caller’s statement of review, **not proof of perception**. Do not ask for separate transcript consent. Stdin does not prevent this session from retaining tool inputs and outputs.

Save any confidently reviewed subset and pass repeatable `--skip-id ID` for candidates with an active user exclusion or technical blocker. Exclusions are checked before body reads and carried forward on successful packet or pending-only responses, including fresh fetches in the same run. An omitted entry alone is not a decision or exclusion. `pending_skipped` means work remains; report the count rather than declaring completion. Technical skips remain pending; they are retried at the end when the blocker clears, not recorded as semantic defer. Never retry a user-excluded ID without explicit permission for that ID. `--retry-skipped` clears saved exclusions: repeat every still-excluded ID in the same call with `--skip-id`, or leave the run pending if you cannot account for them all.

Continue across packets using the returned successor, without another fetch between submissions. For a chunk, verify ID, revision, digest and contiguous byte offsets; submit `[]` for continuation until `end == total`. Never classify a prefix. If retrying a recoverable partial publication, send the identical request with the original delivery and exclusions; inspect `saved_prefix` and `index`. A successor supersedes the old delivery. On lost output, refetch pending work with known exclusions. Only `triage_complete` ends triage; it grants no approval.

### How to decide an ordinary candidate

**First, state the contribution in the decision reason.** What idea, qualified observation, counterexample, question or map does this note contribute? Name a meaningful relationship: for example, which rule does the observation qualify, or which decision does the evidence explain? **What would be lost if only the canonical note or source remained?** Compare the actual texts before claiming equivalence. If nothing distinct remains, say so. Accuracy, historical qualification, cleanup reads, topic similarity and existing link count are not, by themselves, reasons to retain a note.

**Then judge safe reuse from the frozen text.** Would a later reader see the scope and limitations without your rationale? For historical evidence and defensive constraints, name the choice the note explains or the unsafe action it shows why to avoid. Use the following distinctions; the labels are not CLI verbs:

- **Standalone:** Choose `keep` when the frozen note itself explains a distinct contribution and its limits. For example, “The June 2025 review selected mapping A” is worth keeping if the source lists both mappings but only this note records which was selected. If the canonical record already says the same thing, the date alone adds nothing.
- **Extract or merge:** If a meeting recap contains the only counterexample to a canonical rule, use `defer`: name the exception, its source and the target rule. Revisit after the exception and citation have been incorporated and checked. Do not treat the proposed extraction as already done.
- **Project-only provenance:** A dated sign-off might add no general idea but be the only evidence of who authorized a project choice. If that evidence belongs in the project record, use `defer`: identify the destination and verify it preserves the sign-off before reconsidering the original. Do not delete unique provenance merely because it is project-specific.
- **Redundant or expired:** Propose `delete` only after comparing the retained evidence, verifying there is no unique content or provenance, and checking dependencies (including incoming links and open tasks) and the safeguards below. If a dependency is unknown, `defer` with the exact check needed. Expiration nominates a candidate; it is not a blanket deletion rule. `delete` still requires explicit approval of the exact group before application. Propose `clear-expiry` only when the contribution merits retention and its expiry date is inappropriate. There is no merge, archive or expire action.

**Calibrate before rollout:** With an authorized small sample of prior keeps, write a read-only comparison: previous reason, distinct contribution or loss, evidence for the relationship, and proposed disposition. Discuss disagreements before applying the rubric to new reviews. Seek no target mix of actions. This semantic change is not retroactive: do not modify earlier decisions. Every semantic defer needs a concrete follow-up and a condition for reconsideration, not indefinite postponement.

**Legacy clients:** `nn review packet RUN --id ID` reads exactly one pending frozen candidate, refusing oversized output; use exchange for chunks. The original untargeted packet command measures only body bytes, so do not send its output to a bounded model display. `nn review status RUN` reports the frozen pending IDs and previously recorded decisions. For triage, fetch `nn review packet RUN --max-notes N --max-body-bytes B` using the same notebook selector. Set N no higher than the remaining explicit total note budget; never reset that budget on refetch. Defaults: 8 notes and 32768 UTF-8 body bytes (not JSON bytes). `items` contains complete `body` and frozen `candidate` per item, in pending order; an oversized first body is returned alone with `oversize: true`, never split. If a hard user budget cannot accommodate it, stop. A read records nothing. `nn review next RUN` remains the single-note alternative. A revision conflict is a stop condition, not permission to substitute another version. Stop on request or budget exhaustion; resume with the same run ID.
   After each saved decision, use `progress` and `continuation` (also returned by fresh status). For `continue`, review the remaining packet items with individual decisions, then fetch another packet. After partial decisions, refetch starts at the first still-pending item. If a cycle saves no decision while work remains, report a no-progress blocker; do not loop or skip ahead. Single-note clients may execute `next_command` as an argument vector instead. For `blocked`, stop and inspect full status and the identified conflict; do not skip the candidate or infer a safe write. For `awaiting_approval`, execute only the suggested **proposal** read: its IDs exclude already applied entries. Inspect any existing exact-group approval; the signal itself never authorizes mutation. For `triage_complete`, stop triage and report deferred follow-ups separately: decided does not mean resolved.
2. Read the body before `nn review decide RUN ID REVISION ACTION REASON`. Apply the contribution test above before judging safe reuse. Historical and uncertain claims can be useful as qualified; there is no quota for either decision. Choose `defer` when safe reuse depends on context or a correction found only in your rationale; name the specific correction the note needs. In contrast to the dated selection above, defer an undated “Mapping A is current” if only the reviewer knows the date: the note needs the source date and a claim limited to that date. `keep` and `defer` never write a note. `delete` and `clear-expiry` are proposals, not instructions to run standalone mutation commands. Clear-expiry clears a date, not an expiry condition.
3. Show the user `nn review proposal RUN [ID...]`: notebook, run, exact IDs, revisions, actions, reasons, digest. If the user wants a subset, regenerate the proposal for precisely that subset. Obtain **one approval of that exact group**. Never interpret `--auto`, an earlier approval or permission to classify as approval of a new digest.
4. Record that approval with `nn review approve RUN DIGEST [ID...]` using the identical selection. Run `nn review apply RUN DIGEST`. Do not invoke ordinary delete/update as a fallback. Protected notes (tasks, permanent, protocol, reminder), backlinks or changed evidence cause conflicts. The CLI does not cascade deletes. Each successful entry produces a path-limited Git commit. On interruption retry the **same digest**; applied entries are not repeated. If the notebook is busy, retry later.

## Receipt

Report before and after counts for the frozen cohort, the run ID and digest, applied IDs and commit IDs, conflicts and reasons, and residual decisions. A conflict is not an applied action. If status still lists pending IDs, report how many remain and provide the resume command. Saved run state is local to the configuration directory; it is not a cross-run cache.
