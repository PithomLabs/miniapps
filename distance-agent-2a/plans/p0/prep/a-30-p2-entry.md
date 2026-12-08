# A-30 — P2 entry checklist (P2 NOT started; prerequisites + authorization)

**Date:** 2026-12-08. P2 (local-first foundation: Docker PG18, migrations, secrets,
seed, fakes, setup/doctor for the Distance tree) begins ONLY when ALL hold:

- [ ] Miniapps PR #1 merged (skeleton + CI + tracker + golden canonical on `main`).
- [ ] OWNBLOCK-G7 closed: rename executed, `kernel`/`t1`/`runtime` re-tagged,
      resolution re-proven (P2/P3/P4 build Core on `t1/durable`, `t1/river`, kernel).
- [ ] Explicit phased GO for P2 (this P1 authorization does not extend).
- [ ] Studio PR #10 merged (or a documented reason the in-repo golden tree still
      shadows the canonical one during P2 local work).
- [ ] G3b noted (informational for P2: G3b gates P5/P6/P10 *live* legs only;
      P2 local/fake work never needs it).

Non-prerequisites (explicitly): P1-later lane/host migration (independent trees;
proceeds in parallel once G7 closes), Studio PR #9 merge (governance record; P2
engineering does not read it back), Neon/production access (P2 is local-only).

On entry, P2 execution starts from A-20 (Taskfile dev/db tasks), A-12 (schema),
A-18 (cards D-P2-*) with evidence discipline unchanged.
