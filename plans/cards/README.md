# Cards README (A-18 schema)

One file per work unit: `D-<phase>-<nn>.md`. The header block is machine-checked
by `task evidence:collect`; the body is free-form (approach, decision log, residuals).

```
ID: D-P1-01
Phase: P1
Title: Short title
Owner: agent | owner | owner-terminal
State: todo | doing | blocked | review | done
Depends-On: (none) | D-P1-01, D-P1-02
Evidence:
  - plans/evidence/<card-id>/proof.json
  - plans/evidence/<card-id>/transcript.log
Labels: PASS | FAIL | UNPROVEN | NOT-RUN | OWNER-ACTION (per criterion)
```

Rules: `done` requires every Evidence path to exist on disk; every Depends-On ID
must exist; every card must appear in `plans/tracker.md`. Update card + tracker
in the same commit.
