-- AP1-B1: attempt-authorization records + reference grant store
-- (ADR-0021). effect_attempt_authz rows are AUTHORIZATION EVIDENCE
-- (who/which-version/when per effect attempt), written inside the
-- authorization transaction. They carry NO lease, NO adopt, NO
-- fence, NO result, and are NEVER consulted for execution gating
-- (K6/journal gate everything) — enforced by review + the
-- no-read-on-decide-path source test. miniapp_effect_grants is the
-- REFERENCE userland grant table (Minipps may substitute any
-- TxPolicy with row-locked grants + UPDATE-based revocation, but
-- substitution re-proves §20.12 — the linearization lives in the
-- row locks, not in any particular table name).
CREATE TABLE IF NOT EXISTS miniapp_effect_grants (
  subject    TEXT NOT NULL,
  object     TEXT NOT NULL,
  operation  TEXT NOT NULL,
  version    INT  NOT NULL DEFAULT 1,
  revoked_at TIMESTAMPTZ NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (subject, object, operation)
);

-- NOTE: principal is IN the key (not just a column). An adopted
-- worker must authorize under ITS OWN principal: same-(key,attempt)
-- rows for different principals are independent authorizations.
-- Without this, worker B could execute under worker A's recorded
-- authorization without ever being checked (found during AP1-B1
-- test design; see ap1-b1gate-proof in ap1-b1-v1.log).
CREATE TABLE IF NOT EXISTS miniapp_effect_attempt_authz (
  tenant    TEXT NOT NULL,
  namespace TEXT NOT NULL,
  op_key    TEXT NOT NULL,
  attempt   INT  NOT NULL,
  principal TEXT NOT NULL,
  version   INT  NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tenant, namespace, op_key, attempt, principal)
);
