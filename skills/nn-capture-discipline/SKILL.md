---
name: nn-capture-discipline
description: Use when about to take any action that introduces new information not already in the conversation. Load with `nn skills get nn-capture-discipline`.
when_to_use: Before any action that introduces new information not already present in the conversation. Invoke with /nn-capture-discipline.
---

# nn-capture-discipline

The workflow below is not optional for the file-reading and external-service actions named here. Before one of those actions consults a source you did not author this session, Step 1 is required. The gate is the `nn list --search` tool result in the transcript, not a judgment that the search is unnecessary.

**Gate applies (you did not author it):** file reads, web search, URL fetch, documentation, library source, third-party CLI output, spawning an agent to gather facts from external sources, and reading memory files. nn is the canonical memory store — search it before reading memory files.

**Gate does not apply (you authored it this session):** running your own tests, building your own code, reading files you wrote or edited this session.

This workflow governs only the file-reading and external-service actions named above. It does not govern direct structured tools that obtain evidence without performing those actions. Do not substitute an nn retrieval command for another available tool that directly observes the requested relation; choose the tool whose contract supplies the requested evidence.

## Workflow

**Step 1 — Search nn (required; blocks each governed action)**

Before planning a governed action named above, run `nn list --search "<topic>" --json` in its own message. That action is not permitted until this tool result exists in the transcript above it.

This step is not skippable by predicting the result. The only valid basis for proceeding to Step 2 or Step 3 is the actual tool result from this call. "I already know nn won't have this" is not a valid basis — the search must run and return.

After the tool result is visible, quote one specific result title or write "zero results returned." Then answer:
> "What specific claim in the search results, if any, covers the question the external action would answer?"

This question is only answerable by reading the actual results. If the answer requires no inspection of the results, the question has not been engaged with.

**Step 2 — Inspect existing notes (only if results were returned)**

Run `nn show <id>` on the most relevant results. Answer:
> "Does note `<id>` cover the specific question the external action would answer, and if so, which sentence covers it?"

If yes: skip the external action and link or update the existing note instead. If no: proceed to Step 3.

If zero results were returned in Step 1, skip Step 2 and proceed directly to Step 3.

**Step 3 — Do the external action**

Proceed with the fetch, search, file read, or agent spawn — scoped to the topic named in the Step 1 search query. After the action completes, write one sentence stating what the action returned and confirming it falls within that scope.

**Step 4 — Capture or skip (required; based on what the external action returned)**

`nn-capture-skip` is only permitted when ALL of the following hold:
- The external action from Step 3 has completed and its result is visible in the transcript.
- The result was read and a specific claim from it has been named.
- That claim was evaluated against the durability question: "Would this change behavior in a future session with no memory of this one?"
- The answer to the durability question is no, and the reason is stated.

If all four conditions hold: write `Skipping: <named claim> from <source> — <durability reason>.` then run `echo "nn-capture-skip: <that sentence verbatim>"`.

`nn-capture-skip` is not permitted for any other reason — including "no nn results", "result was too long", or "already captured elsewhere" without citing a specific note ID.

If the durability question answers yes: write `Capturing: <finding> from <source>.` then run one of:
- `nn new --title "..." --type <type> --content "..." --no-edit`
- `nn update <id> --append "..." --no-edit`
- `nn link <from> <to> --annotation "..." --type <type>`

## Curate while using a note

Searching, opening a note, and reviewing an expiry queue do not establish usefulness. When a note materially informs a decision or action in ordinary work, verify the claim in context. If keeping the whole note, reframe it where needed, promote a useful draft to reviewed, and clear the date with `nn update <id> --clear-expires --since <modified>`. Preserve conditional expiry. This deliberate decision follows the staleness check; do not re-add the date in the same pass. If only a qualified principle is useful, prefer a verified existing durable home. Read the destination, add only what is absent, and verify the result without relying on the source link. Leave the source to expire rather than promoting or duplicating it.

## nn commands used

```
nn list --search "<topic>" --json
nn show <id>
nn new --title "..." --type <type> --content "..." --no-edit
nn update <id> [--append "..." | --content "..."] --no-edit
nn link <from> <to> --annotation "..." --type <type>
```

## Success criteria

- Every governed action has a `nn list --search` tool result above it in the transcript
- Step 1 answer names a specific result title or states "zero results returned" — not a prediction
- Step 2 answer names the specific sentence in a note that covers the question — not a label
- Step 3 external action result is visible before any capture/skip decision
- Every `nn-capture-skip` names: the specific claim read, the source, and the durability reason
- Every `nn new` / `nn update` / `nn link` is preceded by a `Capturing:` sentence
