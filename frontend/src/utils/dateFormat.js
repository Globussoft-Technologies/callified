/**
 * Default display timezone when no explicit `timezone` is passed. Operators
 * are in India — UTC server time is hard to read at a glance — so we default
 * to IST. Pass an explicit IANA timezone to override per-org.
 */
const DEFAULT_TZ = 'Asia/Kolkata';

/**
 * Format a timestamp string from the database into the org's timezone.
 * MySQL TIMESTAMP is stored as UTC — we append 'Z' if missing so JS parses it correctly.
 *
 * @param {string} dateStr - Date string from DB (e.g. "2026-04-01 12:34:56" or ISO)
 * @param {string} timezone - IANA timezone (e.g. "Asia/Kolkata"); defaults to IST
 * @param {object} opts - Additional Intl.DateTimeFormat options
 * @returns {string} Formatted date string
 */
export function formatDateTime(dateStr, timezone, opts = {}) {
  if (!dateStr) return '—';
  // Ensure the string is treated as UTC
  const normalized = dateStr.endsWith('Z') ? dateStr : dateStr.replace(' ', 'T') + 'Z';
  const date = new Date(normalized);
  if (isNaN(date.getTime())) return 'Invalid date';
  // Year < 2000 means a corrupt MySQL row (zero-date stored as 1899-12-31 or
  // similar Unix-epoch underflow) — rendering it as "Dec 31, 1899" is more
  // misleading than helpful. Issue #78.
  if (date.getUTCFullYear() < 2000) return 'Invalid date';

  const options = {
    year: 'numeric', month: 'short', day: 'numeric',
    hour: '2-digit', minute: '2-digit',
    hour12: true,
    ...opts,
    timeZone: timezone || DEFAULT_TZ,
  };
  return date.toLocaleString(undefined, options);
}

export function formatDate(dateStr, timezone) {
  if (!dateStr) return '—';
  const normalized = dateStr.endsWith('Z') ? dateStr : dateStr.replace(' ', 'T') + 'Z';
  const date = new Date(normalized);
  if (isNaN(date.getTime())) return 'Invalid date';
  if (date.getUTCFullYear() < 2000) return 'Invalid date';

  const options = {
    year: 'numeric', month: 'short', day: 'numeric',
    timeZone: timezone || DEFAULT_TZ,
  };
  return date.toLocaleDateString(undefined, options);
}

export function formatTime(dateStr, timezone) {
  if (!dateStr) return '—';
  const normalized = dateStr.endsWith('Z') ? dateStr : dateStr.replace(' ', 'T') + 'Z';
  const date = new Date(normalized);
  if (isNaN(date.getTime())) return 'Invalid date';
  if (date.getUTCFullYear() < 2000) return 'Invalid date';

  const options = {
    hour: '2-digit', minute: '2-digit', hour12: true,
    timeZone: timezone || DEFAULT_TZ,
  };
  return date.toLocaleTimeString(undefined, options);
}

export function formatLastLogin(dateStr, timezone) {
  return dateStr ? formatDateTime(dateStr, timezone) : 'Not available';
}

// A datetime-local input expects browser-local clock time without an offset.
export function formatDateTimeLocalInput(value) {
  if (!value) return '';
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return '';
  return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}
