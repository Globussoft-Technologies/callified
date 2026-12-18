-- Simplifies outgoing Tata configuration access to one lock per organization.
-- Existing organizations default to Superadmin-only setup. Uncheck the lock
-- explicitly to allow all active organization Admins to manage their own creds.
-- Historical tata_account_managers rows are retained but no longer authorize access.
ALTER TABLE organizations ADD COLUMN tata_setup_locked TINYINT(1) NOT NULL DEFAULT 1;
