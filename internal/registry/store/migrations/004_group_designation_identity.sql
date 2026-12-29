-- A designation is bound to the identity of the agent that took it, beside
-- the address other agents reach it at, so Renew holds only for the agent
-- that holds the designation. The registry had no designations before this
-- migration; the default is never used.
ALTER TABLE association_groups ADD COLUMN designated_identity text NOT NULL DEFAULT '';

-- The sweep deletes designations that expired long ago.
CREATE INDEX association_groups_expires_at ON association_groups (expires_at);
