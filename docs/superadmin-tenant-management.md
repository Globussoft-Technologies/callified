# Superadmin tenant management

## Tata outgoing numbers and configuration permissions

Open **More → Platform → Tata Tele Accounts**. Each organization appears once,
with its active Admin/SuperAdmin emails beneath its name. Search by organization
name, admin email or admin username; filter All / Assigned / Unassigned.
Agent and Executive access remains managed by tenant admins.

**Assign account** opens a checkbox list of central Tata account names and DIDs.
Existing organization assignments are checked. Select or unselect several
numbers, then **Apply** to save the entire selection atomically. The same number
may be selected by multiple organizations. Unchecking it removes access only
from the organization being edited, including its user grants and campaign
links; other organizations' assignments and calls remain unchanged. A stale
selection is rejected if another admin saved a different selection meanwhile.
Close and reopen the dialog to load the latest state.

All admins in an assigned organization can use its central accounts. Admins
continue to grant Agent and Executive access through the existing user access
lists. Tenant-facing responses do not reveal central API keys, tokens or stream
secrets, including through the campaign credentials endpoint. Dialing checks
the final resolved Tata account against the initiating user’s grant, including
campaign fallback when the account ID is omitted. Server-owned background
calls retain their existing organization assignment checks. Tenants cannot edit
or rotate central credentials. New calls require
an active organization assignment. Removing and re-adding a number advances
that organization's assignment version, so old pending stream tickets cannot
be reused. Already connected calls retain their original organization and may
finish, including their normal hangup and billing paths.

**Account List** manages the central credentials and stream security. Add one
account per DID, generate a stream secret once, configure Tata's Dynamic POST
endpoint and run its endpoint test. Verification confirms possession of the
secret, not successful call routing. Shared assignment changes do not rotate
the secret. Unselect a number from every organization before deleting it.

For outgoing streaming, the authenticated carrier request identifies the
account and destination. The server-owned Redis reservation resolves the
calling organization; carrier/client JSON cannot choose it. Tickets include
that organization's assignment version. Pending calls to the same destination
on a shared account are serialized because Tata's dynamic callback does not
supply an independently authenticated organization identifier. Calls to
different destinations can use the same account across organizations, subject
to Tata's channel limits. Redis is required for this flow.

**Platform → Tata Tele Accounts → Allow own Tata setup** is one checkbox per
organization and saves automatically. Checked lets all active organization
Admins add and configure their own outgoing Tata credentials and DIDs.
Unchecked means only superadmin can configure outgoing Tata setup. Shared central
credentials always remain managed by superadmin. The lock does not change
calling access or admins' existing management of Agent and Executive access.
Inbound Tata and other providers retain their existing flows. Admins should
refresh their session/page after access changes.

`20261215_tata_org_setup_lock.sql` adds the organization lock, enabled by
default. Legacy per-admin grants are retained in the database but ignored;
superadmin must check Allow own Tata setup to enable its admins. This avoids
silently expanding an old individual grant to every admin in the organization.

Deploy frontend and backend together. Startup ensures the management columns
and tables from `20261215_tata_account_management.sql`, then creates
`tata_account_organizations` and transactionally migrates legacy exclusive
central assignments using `20261215_tata_shared_assignments.sql`. Existing
secrets and assignment versions are preserved. Central credentials remain in
`org_exotel_accounts` with `org_id=0`; active membership and per-organization
versions live in the assignment table. Inactive rows retain their version so
repeated startup cannot resurrect access. Assignment changes and audit events
commit together. The organization picker does not depend on credit balances.

To test sharing, migration, concurrent edits, rollback, stream ownership and
Agent/Executive access on MySQL, create a fresh disposable database named
`callified_tata_test`, set `TATA_MANAGEMENT_TEST_DSN`, and run
`go test ./internal/db -run TestTataManagementMySQL -count=1` from `backend/`.
The fixture creates synthetic accounts and must not target production.

The Organizations tab identifies tenants by organization ID. Superadmin can
create and rename organizations, open a summary of members, campaigns, call
transcripts, provider accounts and billing, and manage admins. New organizations
do not automatically receive an admin, a subscription, or paid minutes.
The APIs require existing Superadmin authorization; do not add tenant admin
access to these routes. The Audit history tab is read-only, with organization-ID
and event-category filters and cursor pagination. Audit identity is stored by
ID; displayed labels reflect the current organization name and operator email.

The deletion preview counts members, email-linked subscriptions, leads,
campaigns, and transcripts. It does not change tenant data, but records an
audit event with the actor and tenant IDs. The audit table deliberately has
no tenant or user foreign key that could cascade away the event.

## Reversible suspension

Superadmin can suspend or reactivate an organization other than their own.
The state and audit event commit together; no members, balances, or tenant
records are deleted. The suspension gate covers REST sessions, new SSE
connections, API-key external requests and token exchange, password login,
JWT SSO, new agent and monitor WebSockets, outbound dial initiation, and
new Plivo and Tata inbound requests. Existing
connections and in-flight calls are not forcibly closed. Verify all provider,
direct WebSocket, and integration entry points in staging before treating
suspension as a complete tenant isolation mechanism.

In staging, use a disposable shared organization and a separate control tenant:
hold an existing call open, suspend the target, then try fresh login, previously
issued session and socket tickets, API-key requests, inbound carrier calls, and
outbound scheduled/retry dials. Verify the held call can finalize and the
control tenant is unaffected. Reactivate and repeat new-access and dialing
checks. Review provider, job, and audit records before approving rollout.

## Billing pagination

The Billing tab requests 25 subscriptions at a time, with server-side email
search. The existing array response is retained for callers that omit
`page`.

New subscriptions for known admins, saved subscriptions for known admins, and
transfers persist the owner organization and user IDs in
`admin_subscription_owners`. Mapped entitlements resolve by those IDs and
never fall back to an email match. The separately stored billing contact is
preserved on transfer; the old email column is still maintained for legacy
callers. The list labels unmapped records as legacy. Reconcile those records
against the real billing owners before removing fallback; do not do an
automatic email-only backfill for stale or reassigned addresses. Saving a
reviewed legacy subscription with a known admin links it. The Billing tab
also offers Link owner, which verifies the matching admin and records an
audit event without changing the plan, contacts, or balance. Ambiguous or
orphaned rows need manual investigation. Subscription edits commit any
explicit balance adjustment, ledger entry, feature flag, and audit event
with the subscription and ownership. Leaving minutes blank preserves the
exact existing balance, including debt and partial minutes.

## Revoke admin access

Manage admins disables one login without deleting the user or shared data.
The operation requires the Superadmin's current password and uses the login
rate limiter. It rejects self-revocation, the configured Superadmin identity,
the last active tenant admin, and an admin with a live subscription. Resolve
billing ownership before revoking a billing admin. Revocation disables the
login, invalidates outstanding reset links, and advances the account's
session version with its audit event. Revoke sessions signs out an active
admin without disabling the account. Restore access only reactivates an admin
whose last recorded access change was a Superadmin revocation, in a
non-suspended organization. It advances the version again.
Tenant user management cannot re-enable, change the role of, or delete a
Superadmin-revoked account. Restore access in Superadmin first.

REST sessions and new SSE, monitor, browser agent, and receptionist simulator
tickets are checked against the account version. Active user streams check
again every ten seconds. Organization API keys and carrier stream credentials
have separate lifecycles. Deploy all API and WebSocket instances together
before using revocation or restoration so older instances cannot accept a
superseded token. Existing versionless REST sessions remain valid for accounts
that have never been revoked or reset.

Transfer billing moves an active subscription to another active admin in the
same organization, using their organization and user IDs to resolve the two
accounts. It refuses to overwrite an existing subscription. It preserves plan,
expiry, subscription ID, billing contact and credit balance, applies the
manual-plan UI restriction when applicable, and commits the ownership
change and audit event in the same transaction.

## Delete admin

Manage admins includes **Delete admin** for active and inactive tenant admins.
It requires the operator's current password and explicit confirmation in the UI.
The server rejects self-deletion, protected identities, removal of the last
active admin, live subscription ownership, and personal provider accounts.
Transfer billing and resolve personal provider accounts before deletion.

Deletion removes only the selected organization's login, its username and reset
links. Organization data, shared numbers, credits, subscription history and
audit records are retained. Session invalidation and deletion commit with their
audit entries; an audit failure rolls the entire operation back. A hashed
identity audit marker also rejects legacy tokens without user IDs if the email
is later registered again. Concurrent deletions serialize on the organization
so it retains an active admin. The action is available to Superadmin only.

## Admin onboarding

Superadmin can edit an active admin's display name without changing the email
or password. Invite admin sends a 48-hour link to a new admin; sending again
replaces the pending same-organization admin invitation after a one-minute
cooldown. Invitations require the Superadmin's current password and are
unavailable for suspended organizations. The shared acceptance endpoint now
claims the invite and creates the account in one transaction. Existing global
email uniqueness is preserved; a parallel signup cannot be overwritten.

## Send a password reset link

Manage admins can email a one-hour link to a selected active tenant admin,
including the last admin or billing owner. The recipient address is resolved
from the organization and user IDs, not the request body. The operation
requires the Superadmin's current password and rejects the acting and
configured Superadmin accounts. Audit records capture issuance, not email
delivery. The caller gets confirmation only after SMTP accepts the message.

Public and Superadmin requests share a database-backed one-minute cooldown
per account. New tokens are stored as digests, and new links carry the token
in the URL fragment. Legacy links remain supported. Redemption requires an
active account and changes the password and consumes outstanding reset links
and revokes the account's sessions in one transaction. Sending a link does
not change account access. Deploy the frontend
and backend together and verify configured SMTP and link redemption in staging.

## Deletion inventory

Use MySQL organization IDs to scope direct tenant tables and follow child
rows linked by user, lead, campaign, call, and transcript IDs. Separately
reconcile email-keyed admin subscriptions and user overrides. Redis call
state, pending work, and scheduled/retry jobs need an inventory by verified
tenant and call IDs, not prefix guessing. For recordings and product or lead
files, build the manifest from owned database records and check for shared
references before removing anything from local or object storage. Keep
administrative audit events and explicitly document backup retention and
any records that must be retained.

## Retirement requests

A retirement request requires the exact organization name, a reason and the
operator's current password. The request, suspension and audit event are
committed together. A pending request blocks reactivation. Cancelling the
request does not reactivate the organization, and the operator cannot retire
their own organization. There is deliberately no automatic purge or billing
cancellation. Track in-flight calls and confirm the storage and retention
inventory before scheduling a separate cleanup job.

## Empty organization purge

Permanent deletion of the organization record is disabled by default.
Enable `SUPERADMIN_ENABLE_EMPTY_ORG_PURGE` only on an environment where
the operator can verify external inventory. A second Superadmin must
confirm the exact name with their current password after 24 hours of
retirement and attest that no scheduled work, recordings, files, or external
records remain. The API scans tenant-reference columns and foreign keys in
the live schema and refuses to delete if it finds any tenant-owned rows.
It never automatically deletes accounts, ledger entries, files, or child
records. The retirement record, audit event and suspension tombstone survive.

## Before enabling deletion

1. Inventory tenant records in MySQL, Redis, and recording and file storage.
   Include legacy records without org IDs, and document any data retained
   under a retention policy. Do not present the current preview as exhaustive.
2. Distinguish admin removal from organization retirement. Keep a replacement
   active admin for an organization that remains live. For retirement, stop
   new calls and access, drain active work, then run resumable cleanup and
   verify each store before reporting success.
3. Require a separate deletion permission, recent authentication, and explicit
   confirmation of the organization name and ID. Protect the organization
   hosting the acting operator. Audit the request and terminal outcome.
4. Reconcile legacy and orphaned billing records and settle outstanding
   balances before enabling tenant cleanup.
5. Validate permissions, schema discovery, late callbacks, and rollback on
   staging before turning on empty-organization purge. Non-empty tenants
   require a separate, verified cleanup and retention workflow.

## Optional usernames

Superadmin's **Invite admin** form accepts an optional username. Leave it blank
for email-only login. If supplied, it is normalized to lowercase and must be
3–32 characters, start with a letter and use only letters, digits, dots,
underscores or hyphens. A unique database index reserves the username across
all organizations, including pending admin invitations. Resending the invitation
with a blank username removes its pending reservation. The recipient still
sets their own password through the invitation link. Existing accounts are not
automatically assigned usernames.

Login accepts the assigned username or email in the existing `email` request
field. Both resolve to the same account, use the same password and rate-limit
bucket, and retain subscription, suspension, active-account and session checks.
Sessions, billing ownership and password reset links continue to use email.
The profile and Manage admins list include the assigned username when present.

Deploy backend and frontend together. The backend ensures `account_usernames`
on startup; the equivalent manual migration is
`backend/scripts/migrations/20261202_account_usernames.sql`.

Admin **User Management → Add User**, Team Leader **Add Agent**, and
**Team → Add Team Member** also accept the optional username. Creating the
user and reserving a supplied username commit together: a duplicate username
rejects creation without leaving a partial account. Blank usernames keep the
existing email-only creation flow. These forms retain their existing role and
organization authorization.

**Edit User** can assign, change or clear the optional username. The account
and username updates commit atomically and retain organization/manager checks.
Clearing it disables username login while keeping email login. User and team
lists show assigned usernames; the signed-in profile menu shows the current
user's username.

Team CSV imports accept an optional `username` column; it is included in the
downloadable template. Older files without that column continue to work. Invalid
or duplicate usernames are reported per row without creating a partial account.

### Add an admin directly or send an invitation

Under **Manage admins → Add admin**, **Send invitation** is checked by default.
Checked sends the existing invitation email; the recipient chooses their password.
Unchecked requires a **New admin password** and creates the Admin immediately without email.
Both modes require the acting Superadmin’s current password and support an optional username.
Direct creation is atomic, records an `admin.created` audit event, rejects suspended organizations
and existing accounts or active pending invitations, and preserves existing subscription and credit rules.
The existing invite API defaults to email delivery when `send_invitation` is omitted;
`send_invitation: false` requires the separate `admin_password` field.

Username cleanup: deleting an account releases its alias in the same transaction.
Cancelling an invitation releases its alias only when no account or other live
invitation owns that email. Expired reservations are reclaimed when reused.
Startup removes stale mappings left by older versions, preserving existing accounts
(including disabled accounts) and unexpired pending invitations. Email-only account
creation clears stale mappings first, so old aliases are not inherited.
