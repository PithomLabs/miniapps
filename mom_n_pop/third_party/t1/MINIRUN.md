# T1 `minirun` slot mapping (no new code — frozen kernel surface)

The T1 catalogue `minirun` slot is satisfied DIRECTLY by frozen
`kernel/minirun` (M5-proven, K3-tx + F1 conformance). There is no
`t1/minirun` package by design: a wrapper would be pure
indirection and a second authority risk. Miniapp apps import
`kernel/minirun` for Class B/C execution safety.

## Callable surface for apps (verified via `go doc ./minirun`)

Execution: `Tick`, `RunBatch` (policies: `TickPolicy`,
`BatchPolicy`; handlers: `TickFunc`, `BatchFunc`;
`HandlerCtx`/`AttemptCtx`).
Effects: `DoEffect`, `AdoptAndDecide`, `DoResume`, `DoResolve`,
`ResumeEffect` (`EffectSpec`, `AttemptFunc`, receipts).
Cancellation: `RequestTickCancel`, `SettleTickCancel`,
`CancelBatch`, `SettleBatchCancel` (+ `*CancelRequest`,
`*CanceledError` types).
Permissions/objects: `TickPermission`, `BatchPermission`,
`TickCancelPermission`, `BatchCancelPermission`, `TickObject`,
`BatchObject`.
Errors vocabulary: `DriverConflictError`, `TickTimeoutError`,
`BatchTimeoutError`, `ItemTimeoutError`, `EffectFailedError`,
`EffectUnknownError`, `EffectInProgressError`,
`UnconfirmedEffectError` (fenced/in-progress ⇒ redrive, never
terminal failure — F1 contract).
Stores: `Stores`, `Bundle`, `MemoryStores`; cursors via
`CursorStore`, `CursorKey`, `Cursor`.

## Frozen-semantics restatement (what apps may assume)

Single-winner claims + fencing + redrive; K6 conditional
decisions; cancel request/settle convergence; renewal-hook +
record-gate quiescence; caller-cancel/detached-record parity.
Apps MUST NOT reimplement any of this (no private minirun).

## Conformance

Existing kernel M5 suites (kerneltest both legs + cancel +
redrive + F1 mapping tests). T1 adds no duplicate suite; the
Golden Path exercises the surface end-to-end instead.
