---
name: callified-admin-billing-review
description: Review or verify Callified changes to Superadmin tenant lifecycle, account access, billing ownership, credit accounting, or tenant isolation. Use for defensive review and regression checks, not deployment or routine styling.
---

# Callified Admin and Billing Review

Start at route registration in `backend/internal/api/server.go`, then follow authorization, the handler, and database writes. Consult `docs/superadmin-tenant-management.md` when present. Confirm behavior in the checked-out branch; newer workflows may not exist in all branches.

- **Tenant isolation:** Verify targets are resolved inside the organization that owns them. Test another tenant's identifiers and a lower-privileged session. Confirm rejection produces no writes. Keep Superadmin authorization distinct from tenant-admin permissions.
- **Admin lifecycle:** Distinguish disabling a login, revoking sessions, restoring access, and deleting records. Check protected and last-admin rules, reauthentication, and whether old credentials stay invalid after restoration across relevant session and ticket types. Preserve in-flight calls where the operation promises it.
- **Billing:** Trace the plan owner, billing contact, organization balance, ledger, and audit event. Check rollback, duplicate callbacks, and concurrent charging. New calls require positive balance; already-started billable calls deduct the full charge, even into debt. Blank minutes preserve the existing balance. Do not map ambiguous legacy ownership based on an email match alone.
- **Retirement:** Separate reversible suspension from permanent cleanup. Check inventory coverage, preserve audit records and required tombstones, and confirm another tenant's records are unaffected. Use synthetic fixtures or a disposable database; a review does not authorize deletion, balance changes, or access to production records.

Run focused Go tests in the affected packages and broaden coverage for shared authorization and transactions. Validate migration, locking, and rollback on disposable MySQL when available; mocks alone cannot establish database behavior. When reviewing, report findings by severity with file and line references, then state remaining verification gaps.
