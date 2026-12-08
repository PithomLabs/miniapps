# golden-summarizer (v2.2 Class A golden Miniapp)

Document-intake Command (deterministic: validate + record the
request, start the producer) plus the provider summarization
Job registration (durable execution arrives with the Phase 3
runtime; admission, derivation, and unit proofs run today).

Self-contained module: the Studio SDK is path-pinned to `./third_party/sdk`
(the `require` version in `go.mod` names the pinned upstream; CI's drift gate
proves the mirror byte-identical to it). Path-pinning (not vendoring-through-
network) is required because Studio's sandbox validation builds each Miniapp
tree offline (`GOPROXY=off`). See the nested-modules allowlist + D-P1-02 evidence.
