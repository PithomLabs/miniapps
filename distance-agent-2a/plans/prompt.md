# Correct the Distance Miniapps Repository Structure Before Proceeding

The P1-now delivery created the canonical `PithomLabs/miniapps` monorepo, but it did not materialize the two explicitly agreed Distance role directories.

This is a repository-structure discrepancy that must be corrected before further Distance implementation work.

## 1. Preserve the agreed canonical structure

The canonical repository root is:

`/home/chaschel/Documents/go/miniapps`

The required structure is:

```text
miniapps/
├── go.mod
├── contracts/
├── distance-agent-2a/
│   ├── README.md
│   ├── plans/
│   └── [Role 2a implementation, in its authorized phase]
├── distance-agent-2b-ui/
│   ├── README.md
│   └── [Role 2b Core and UI implementation, in its authorized phase]
├── golden-summarizer/
├── plans/
├── scripts/
└── Taskfile*.yml
```

The exact directory names are locked. Do not rename them, substitute `distance/`, or introduce another repository.

There is one root Go module:

`github.com/PithomLabs/miniapps`

Do not create nested Go modules for either Distance role without a documented architectural justification and explicit owner approval of an exception.

## 2. First investigate; do not overwrite

Before changing anything:

- Verify the actual local Git root and its relationship to the specified path.
- Inspect all local branches, remote branches, worktrees, uncommitted files, ignored files, and untracked planning material.
- Confirm `origin` and the current PR #1 head.
- Inspect the contents of both expected directories, especially `distance-agent-2a/plans/`.
- Identify where the P1 work was actually checked out and whether the local checkout is simply on `main` rather than `p1/skeleton-golden`.

Do not delete, reset, clean, overwrite, relocate, or silently abandon existing planning material. Do not clone over an occupied directory. If the correct local checkout cannot safely be reconciled, document the exact conflict and stop that operation.

## 3. Correct the repository structure

Work from the existing `p1/skeleton-golden` branch and update PR #1 where safe.

Create tracked, purposeful directory documentation:

**`distance-agent-2a/README.md`**
- Defines Role 2a as the bounded, conversational business-agent runtime.
- Establishes the dedicated persistent Fly Sprite deployment target.
- Documents the six-tool authority boundary and Core-mediated effects.
- Links to and preserves existing planning and P0 evidence.
- Explicitly distinguishes this product agent from Studio's coding agent.

**`distance-agent-2b-ui/README.md`**
- Defines Role 2b as the deterministic business authority.
- Documents ownership of durable business records, conversations, runs, tool calls, budgets, outbox, idempotency, fencing, and audit evidence.
- Defines the operator UI as a separate presentation layer that cannot acquire independent business authority.

**`contracts/README.md`**
- Defines the shared public contracts boundary between the two roles.
- Documents versioning and compatibility expectations.
- Prohibits cross-role imports of implementation internals.

Preserve all existing files under `distance-agent-2a/plans/`. Do not replace them with new summaries or duplicate planning documents unnecessarily.

Update the root README so it accurately reflects the two role directories and distinguishes structural scaffolding from implemented functionality.

The directories must be tracked in Git. Empty directories or untracked local files do not satisfy this task.

## 4. Respect implementation and architecture boundaries

This task is a structural reconciliation, not authorization to implement Role 2a or Role 2b.

Do not:
- Start P2 or any later phase.
- Implement business logic or agent loops.
- Introduce new databases, APIs, credentials, or infrastructure.
- Modify Studio or the existing Studio PRs.
- Change the established six-tool contract or authority boundaries.
- Create a second root module or silently introduce nested modules.
- Merge PR #1 or any other PR.

Recheck the sandbox's self-contained build requirement discovered during P1. Determine whether it affects the future Distance role build layout. Record any incompatibility with the locked single-root-module decision as an explicit architectural finding; do not resolve it by silently changing the agreed structure.

## 5. Make the structure verifiable

Add a lightweight repository/CI structural check ensuring that:

- Root `go.mod` declares `github.com/PithomLabs/miniapps`.
- Both exact role directories exist and contain their required README files.
- The shared `contracts/` directory exists.
- Existing P0 planning and evidence files remain present.
- No unauthorized nested Go modules have appeared.

Run all applicable existing P1 gates, including build, import guard, unit tests, policy checks, tracker checks, and CI.

Update the tracker and evidence with the exact commit SHA and paths.

## 6. Deliver and report

Update PR #1 with a focused commit; do not create an unrelated replacement PR unless the existing branch cannot safely be updated.

Verify both:
1. The remote PR tree contains the agreed structure.
2. The local paths under `/home/chaschel/Documents/go/miniapps/` resolve to the same committed structure.

Report the actual Git root, branch, commit SHA, exact directory tree, preserved planning files, test results, and PR link.

**Acceptance condition:** The agreed repository organization must visibly and verifiably exist both locally and in the canonical GitHub repository. The existence of the directories must not be misrepresented as completed Role 2a/2b implementations.

After this correction, preserve the existing gates and continue only with independently authorized preparation. P2 remains locked until its explicit GO.

**Do not stop to ask questions that can be answered by repository inspection. Preserve existing work, resolve the discrepancy, provide evidence, and do not merge anything.**