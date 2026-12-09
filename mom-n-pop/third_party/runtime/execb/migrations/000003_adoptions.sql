-- AP1-D-04: version-adoption attested log (operator-driven
-- Flow migration). Append-only (adoptions are history —
-- re-adoptions tell a story, never overwrite). The intake pin
-- (callee_version + callee_def_fp) is the LIVE routing truth;
-- this table is the WHO/WHY trail (OP + audit read it; nothing
-- routes from it — no second routing authority).
CREATE TABLE IF NOT EXISTS miniapp_version_adoptions (
  id            BIGSERIAL PRIMARY KEY,
  tenant_id     TEXT        NOT NULL,
  operation     TEXT        NOT NULL,
  logical_key   TEXT        NOT NULL,
  from_version  INTEGER     NOT NULL,
  to_version    INTEGER     NOT NULL,
  from_fp       TEXT        NOT NULL,
  to_fp         TEXT        NOT NULL,
  actor         TEXT        NOT NULL,
  reason        TEXT        NOT NULL,
  adopted_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT miniapp_adoptions_attested CHECK (
    actor <> '' AND reason <> '')
);
CREATE INDEX IF NOT EXISTS miniapp_adoptions_target_idx
  ON miniapp_version_adoptions (tenant_id, operation, logical_key, id);
