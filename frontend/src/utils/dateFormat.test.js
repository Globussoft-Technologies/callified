import assert from 'node:assert/strict';
import test from 'node:test';
import { formatDateTimeLocalInput } from './dateFormat.js';

test('formats datetime-local values in the browser timezone, including seasonal offsets', () => {
  const originalTimezone = process.env.TZ;
  try {
    process.env.TZ = 'Asia/Kolkata';
    assert.equal(formatDateTimeLocalInput('2027-01-01T09:00:37Z'), '2027-01-01T14:30');

    process.env.TZ = 'America/New_York';
    assert.equal(formatDateTimeLocalInput('2027-01-01T02:00:00Z'), '2026-12-31T21:00');
    assert.equal(formatDateTimeLocalInput('2027-07-01T09:00:00Z'), '2027-07-01T05:00');
  } finally {
    if (originalTimezone === undefined) delete process.env.TZ;
    else process.env.TZ = originalTimezone;
  }
});

test('leaves missing and invalid datetime-local values blank', () => {
  assert.equal(formatDateTimeLocalInput(undefined), '');
  assert.equal(formatDateTimeLocalInput('invalid'), '');
});
