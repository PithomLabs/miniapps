-- Miniapp-owned schema v4: contacts sink (slice C production store).
CREATE TABLE IF NOT EXISTS contacts (
  tenant     TEXT NOT NULL,
  contact_id TEXT NOT NULL,
  name       TEXT NOT NULL DEFAULT '',
  email      TEXT NOT NULL DEFAULT '',
  phone      TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (tenant, contact_id)
);
