# ADR-0072: Move weekly review into a dedicated skill with tiered autonomy

**Status:** Accepted
**Date:** 2026-11-13

## Context

Weekly review is currently the `--weekly` mode of `nn-session-debrief`. Its step 5 reports stale drafts and expired notes but ends each disposition with "surface" or "propose", so a model following it literally lists candidates and stops. The expired-note sweep also reads, searches, appends and deletes one note at a time, which exhausts context on a large backlog before the count reaches zero. Step 5 has no completion artifact and no terminal state, and the weekly instructions sit inside a session-oriented skill whose steps 1-4 do not apply to a notebook-wide pass.

Users differ in how much deletion they will delegate. Because every operation is one Git commit, deletion is recoverable, which makes unattended cleanup affordable for users who want it, but it must not be the shared default.

## Decision

Add an embedded skill, `nn-weekly-review`, and make `nn-session-debrief --weekly` delegate to it.

The skill defines two modes. The default classifies each bucket and asks once per bucket, not once per note. `--auto` runs without confirmation.

Cleanup is tiered. Cheap cases (expired `daily` notes, and situational notes with no backlinks and no durable principle) are deleted in bulk by one filtered command. Notes carrying a durable principle are batched into append-or-new before deletion. Stale drafts follow the existing link-count rule: no links in either direction is deletable, outbound links only is linked or promoted.

Termination is observable, not descriptive. A loop re-runs `nn list --expired --count` (or the bucket's own filtered count) after each page and stops when the count is `0`, when a full pass leaves the count unchanged, when the page budget is spent, or when the user says stop. Items needing judgment accumulate in a residual list instead of interrupting.

Guards hold in every mode. `protocol` and `permanent` notes are never deleted automatically, and a note with backlinks is not deleted until its key claim is inlined into each dependent. Every run ends with a receipt of before and after counts, deleted IDs and the residual list.

Which mode a user gets by default is a user policy, expressed in a global protocol note, so the shared skill stays conservative.

## Resumable review amendment

Use `nn review start --bucket expired` to freeze a cohort (repeat `--bucket` for a union). `next RUN` yields exact candidate body and revision; `status RUN` gives undecided IDs and recorded reasons. `decide RUN ID REVISION ACTION REASON` records keep, defer, delete or clear-expiry outside the notebook. `proposal RUN [ID...]` and `approve RUN DIGEST [ID...]` bind a group to this notebook, run and exact entries. Approval is not execution. `nn review apply RUN DIGEST` uses the same notebook-directory inode lock as normal notebook CLI commands on supported Unix platforms. The lock is nonblocking: a concurrent command reports a busy error instead of holding an editor or a Git hook in a nested wait. It holds the lock across the whole group without recursively invoking CLI commands. Other platforms reject apply. Old binaries, unrelated Git commands, manual editors and remote filesystems without working advisory locks are outside this guarantee. Do not use those concurrently. The approved note must be tracked and clean. Each mutation uses a path-limited Git commit and never cascades. A file-backed per-entry intent precedes the mutation and a receipt follows the commit; retry with the original digest. A retry recognizes a commit by its operation marker, parent, exact changed path and postimage, even if other commits followed. Otherwise an ambiguous HEAD change fails closed for manual reconciliation. A failed Git hook can leave an uncommitted authorized postimage: do not assume an error rolled it back. Inspect `git status`, the entry intent and any receipt under `$NN_CONFIG_DIR/review-runs/RUN/`; retry the same digest after fixing the cause, and never infer success from a missing file alone. Protected notes, changed revisions, unreadable backlink evidence and inbound links are conflicts. This amendment supersedes the earlier per-bucket/auto authorization and count-only restart design below. No cross-run decision cache is used.

## Curation during ordinary use

Finding an expiring note in search or review is not evidence that it should be kept. When a note materially informs ordinary work, verify and retain the whole claim (reframing if needed and clearing the date, not its conditional expiry), or extract only its qualified principle into a verified durable home. In the latter case the original keeps its date. A weekly sweep is not a second semantic review of everything that reaches expiry.

## Frozen expiry deletion

`nn review expiry-preview` freezes the entire expired group. The v2 digest includes notebook, run, sorted IDs, file revisions, protected classes, task flags, incoming source IDs, edge fingerprints and whether each source would survive. Old reports and ordinary proposals do not authorize this path. `nn review expiry-approve RUN DIGEST` records consent; `nn review expiry-apply RUN DIGEST` rechecks under the notebook lock. Do not run external editors or Git concurrently. Incoming references in surviving notes become dangling; no referrer is edited. The expiry exception to ordinary task and backlink protections is limited to this group.

A semantic conflict stops the whole group rather than changing who survives. New arrivals are not included, but their edges to frozen entries affect validation. After checking clean tracked preimages, persist a group intent, unlink only the approved paths, and make **one** path-limited notebook commit. A filesystem interruption is not an atomic rollback: some files may be absent before the commit. On retry at the same HEAD, reconstruct journaled missing notes from verified Git preimages and recheck the full graph before continuing. A different HEAD is accepted as completion only on proof of the exact parent, operation marker and deletion set. Otherwise stop for manual reconciliation. The private `expiry.receipt` records applied or conflict dispositions and protected exclusions. The approving user can separately restore from Git history; the workflow does not rewrite or clean up dangling references.

## Consequences

- `--weekly` in `nn-session-debrief` shrinks to a pointer, removing duplicated sweep logic.
- Skills are embedded with `//go:embed nn-*`, so no Go registration change is needed.
- The loop is resumable: its state is the filtered query count, so a context reset loses nothing.
- A user who sets `--auto` as their default accepts that deletions happen without review. They remain recoverable through Git history.
