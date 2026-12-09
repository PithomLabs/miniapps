// Package eval is the P5 agent eval harness (Role 2a): a
// manifest-pinned scenario corpus (testdata/corpus/v1/) executed
// hermetically against the scripted model + simulated Core, with
// per-case verdicts and a reproducibility digest. Scores
// complement — never substitute for — the deterministic
// authorization/schema batteries (D-P5-02..06): the corpus pins
// MACHINERY behavior under scripted model decisions (replay,
// convergence, refusal plumbing, stop rules); it does not grade
// model judgment, which needs live legs (OWNER ACTION after G3b —
// see g3b-request-v1.md, explicitly NOT RUN here).
package eval
