# G3b live-model request (frozen v1, 2026-12-09)

Status: **OPEN — OWNER ACTION. All live legs NOT RUN.**

This request is frozen as the complete owner-action list gating
P5 live model legs. Nothing here authorizes spending, provisioning,
or credential handling by the agent; the owner acts in their own
terminal and hands verified facts back. Until then the Connector
stub refuses every live call with `ErrConnectorLiveRefused`, and
all model evidence below P5 ships from the deterministic scripted
fake (labeled as such — fake evidence is never claimed as live).

## 1. Required facts

| # | Fact | Needed for | Status |
|---|------|------------|--------|
| G3b-1 | Connector dashboard URL + project/location | Finding the binding | OWNER-TO-FILL |
| G3b-2 | Verified connector identity (service account / principal) | `Verification.Identity` | UNVERIFIED |
| G3b-3 | Verified connector type (model family/endpoint class) | `Verification.Type` | UNVERIFIED |
| G3b-4 | Verified permissions (least-privilege grant set) | `Verification.Permissions` | UNVERIFIED |
| G3b-5 | Verified scope (tenant/project binding) | `Verification.Scope` | UNVERIFIED |
| G3b-6 | Tool-calling support (structured outputs proven) | `Verification.ToolCalling` | UNVERIFIED |
| G3b-7 | Spend cap + alerting for eval legs | Cost control | OWNER-TO-FILL |

Credential material (if any) stays owner-held: the agent must
never see keys/tokens (the stub has no field for one by design).
If the binding needs a secret the stub cannot hold, that is a
new dependency-policy decision first, not a quiet edit.

## 2. Verification steps (owner terminal, agent witnesses)

1. Owner opens G3b-1 and reads out G3b-2..G3b-6 values.
2. Agent records each fact with source (URL + timestamp) in a
   versioned `g3b-facts-v1` evidence file (values redacted to
   identities/scopes — no secret bytes, ever).
3. Agent runs read-only verification legs (model list/describe
   or equivalent; zero spend): each Verification dimension flips
   only on observed proof, never on assertion.
4. Tool-calling (G3b-6) proves via one schema-constrained call
   returning a valid v1-shaped tool call (scripted prompt, spend
   logged against G3b-7).

## 3. Live legs (defined, NOT RUN)

| Leg | What | Spend | Status |
|-----|------|-------|--------|
| L1 | Read-only verification (§2.3) | ~zero | NOT RUN |
| L2 | Tool-calling proof (§2.4) | 1 call | NOT RUN |
| L3 | Eval corpus spot-check (3 scenarios, live model, fake Core) | ~10 calls | NOT RUN |

L3 replays corpus scenarios with the live model behind the SAME
harness: divergences from scripted verdicts are findings about
model judgment, never harness failures. No live leg touches
production data, provisions infra, or spends beyond G3b-7.

## 4. Evidence labeling standard

Every P5 model claim carries one label: `fake` (scripted
deterministic double), `live` (observed owner-terminal run with
transcript), or `unverified` (asserted, not run). A `live` claim
without a transcript reference is a defect. Current ledger: all
D-P5-03..D-P5-07 model evidence is `fake`; L1–L3 are `unverified`
(definition only) until run.
