import React, { useState, useEffect } from 'react';
import { Alert, Button, ConfigProvider, Input, Modal, Space, Tabs, theme } from 'antd';
import { useAuth } from '../contexts/AuthContext';
import { useTheme } from '../contexts/ThemeContext';
import { API_URL } from '../constants/api';
import { formatDateTimeLocalInput, formatLastLogin } from '../utils/dateFormat';
import AppIcon from '../components/common/AppIcon';
import AppSelect from '../components/common/AppSelect';
import SuperAdminOrganizations from './SuperAdminOrganizations';
import SuperAdminAuditHistory from './SuperAdminAuditHistory';
import './SubscriptionsPage.css';

const PLAN_OPTIONS = [
  { value: 'trial', label: 'Trial' },
  { value: 'standard', label: 'Standard (AI features enabled)' },
  { value: 'manual', label: 'Manual calls only (AI features hidden)' },
];

function subscriptionEditEmail(subscription) {
  return subscription.owner_email || (subscription.owner_linked ? '' : subscription.admin_email);
}

function defaultSubscriptionExpiry() {
  const date = new Date();
  date.setDate(date.getDate() + 30);
  return { input: formatDateTimeLocalInput(date) };
}

export default function SubscriptionsPage({ apiFetch }) {
  const { currentUser } = useAuth();
  const { isDark } = useTheme();
  if (!currentUser?.is_super_admin) return <h2>Access denied</h2>;
  return <ConfigProvider theme={{ algorithm: isDark ? theme.darkAlgorithm : theme.defaultAlgorithm, token: { colorPrimary: '#6366f1', borderRadius: 8 } }}>
  <section className="superadmin-page">
    <h1>Superadmin</h1>
    <Tabs defaultActiveKey="organizations" items={[
      { key: 'organizations', label: 'Organizations', children: <SuperAdminOrganizations apiFetch={apiFetch} /> },
      { key: 'billing', label: 'Billing', children: <SubscriptionBilling apiFetch={apiFetch} /> },
      { key: 'audit', label: 'Audit history', children: <SuperAdminAuditHistory apiFetch={apiFetch} /> },
    ]} />
  </section>
  </ConfigProvider>;
}

function SubscriptionBilling({ apiFetch }) {
  const { currentUser } = useAuth();
  const [email, setEmail] = useState('');
  const [expiry, setExpiry] = useState(defaultSubscriptionExpiry);
  const [plan, setPlan] = useState('standard');
  const [initialPlan, setInitialPlan] = useState(null);
  const [minutes, setMinutes] = useState('');
  const [isActive, setIsActive] = useState(true);
  const [loading, setLoading] = useState(false);
  const [message, setMessage] = useState(null);
  const [error, setError] = useState(null);
  const [lookupEmail, setLookupEmail] = useState('');
  const [subscription, setSubscription] = useState(null);
  const [lookupLoading, setLookupLoading] = useState(false);
  const [subscriptions, setSubscriptions] = useState([]);
  const [listLoading, setListLoading] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [page, setPage] = useState(1);
  const [hasNext, setHasNext] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [ownerReview, setOwnerReview] = useState(null);

  const formBusy = loading || lookupLoading;

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ page, search: searchQuery });
    setListLoading(true);
    apiFetch(`${API_URL}/admin/subscriptions?${params}`, { signal: controller.signal })
      .then(async res => {
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || 'Failed to load subscriptions');
        if (!controller.signal.aborted) {
          setSubscriptions(data.subscriptions);
          setHasNext(data.has_next);
        }
      })
      .catch(err => {
        if (!controller.signal.aborted) {
          setSubscriptions([]);
          setHasNext(false);
          setError(err.message);
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) setListLoading(false);
      });
    return () => controller.abort();
  }, [apiFetch, page, searchQuery, refresh]);

  const showMessage = (text, type = 'success') => {
    setMessage({ text, type });
    setTimeout(() => setMessage(null), 5000);
  };

  const loadSubscription = (record) => {
    const accountEmail = subscriptionEditEmail(record);
    if (!accountEmail) return;
    setEmail(accountEmail);
    setPlan(record.plan);
    setInitialPlan({ value: record.plan, accountEmail });
    setMinutes('');
    setIsActive(record.is_active);
    setExpiry({ input: formatDateTimeLocalInput(record.expires_at), original: record.expires_at, accountEmail });
  };

  const planOptions = !initialPlan || PLAN_OPTIONS.some(option => option.value === initialPlan.value) ? PLAN_OPTIONS : [
    { value: initialPlan.value, label: `${initialPlan.value || 'Unspecified'} (stored plan)` },
    ...PLAN_OPTIONS,
  ];

  const handleCreateOrUpdate = async (e) => {
    e.preventDefault();
    if (formBusy) return;
    setError(null);
    setLoading(true);
    try {
      const res = await apiFetch(`${API_URL}/admin/subscriptions`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          admin_email: email,
          expires_at: expiry.accountEmail === email ? expiry.original : new Date(expiry.input).toISOString(),
          ...(initialPlan?.accountEmail === email && initialPlan.value === plan ? {} : { plan }),
          ...(plan !== 'manual' && minutes !== '' ? { minutes: Number(minutes) } : {}),
          is_active: isActive,
        }),
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || 'Failed to save subscription');
      showMessage(`Subscription ${data.status} for ${data.admin_email} until ${new Date(data.expires_at).toLocaleDateString()} ${data.plan !== 'manual' ? `with ${data.minutes_available || 0} minutes` : 'with unlimited manual calls'}`);
      setSubscription(record => {
        if (!record || subscriptionEditEmail(record)?.toLowerCase() !== data.admin_email.toLowerCase()) return record;
        // The save response does not include the lookup's ownership metadata.
        return {
          ...record,
          expires_at: data.expires_at,
          plan: data.plan,
          is_active: data.is_active,
          status: data.status,
          minutes_available: data.minutes_available,
          last_login_at: data.last_login_at ?? record.last_login_at,
        };
      });
      setEmail('');
      setExpiry(defaultSubscriptionExpiry());
      setPlan('standard');
      setInitialPlan(null);
      setMinutes('');
      setIsActive(true);
      setPage(1);
      setRefresh(value => value + 1);
    } catch (err) {
      setError(err.message);
    }
    setLoading(false);
  };

  const handleLookup = async (e) => {
    e.preventDefault();
    if (formBusy) return;
    setError(null);
    setSubscription(null);
    setLookupLoading(true);
    try {
      const res = await apiFetch(`${API_URL}/admin/subscriptions/${encodeURIComponent(lookupEmail)}`);
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || 'Subscription not found');
      setSubscription(data);
      if (!subscriptionEditEmail(data)) throw new Error('The billing owner is unavailable. This subscription cannot be edited.');
      loadSubscription(data);
    } catch (err) {
      setError(err.message);
    }
    setLookupLoading(false);
  };

  const inputStyle = {
    width: '100%',
    padding: '10px 12px',
    borderRadius: 8,
    border: '1px solid #d1d5db',
    fontSize: 14,
    outline: 'none',
    boxSizing: 'border-box',
  };

  const labelStyle = {
    display: 'block',
    marginBottom: 6,
    fontSize: 13,
    fontWeight: 600,
    color: '#374151',
  };

  const cardStyle = {
    background: '#fff',
    borderRadius: 12,
    padding: '1.5rem',
    boxShadow: '0 1px 3px rgba(0,0,0,0.08)',
    border: '1px solid #e5e7eb',
    marginBottom: '1.5rem',
  };

  if (!currentUser?.is_super_admin) {
    return (
      <div style={{ padding: '2rem', textAlign: 'center', color: '#6b7280' }}>
        <h2>Access Denied</h2>
        <p>You do not have permission to manage subscriptions.</p>
      </div>
    );
  }

  return (
    <div className="superadmin-billing">
      <h1 style={{ fontSize: '1.6rem', fontWeight: 700, marginBottom: '1.5rem', color: '#111827' }}>
        <AppIcon name="shield" /> Subscription Management
      </h1>

      {message && (
        <div style={{
          background: message.type === 'success' ? 'rgba(34,197,94,0.12)' : 'rgba(245,158,11,0.12)',
          border: `1px solid ${message.type === 'success' ? 'rgba(34,197,94,0.4)' : 'rgba(245,158,11,0.4)'}`,
          color: message.type === 'success' ? '#15803d' : '#92400e',
          borderRadius: 8,
          padding: '12px 16px',
          marginBottom: '1rem',
          fontSize: 14,
        }}>
          {message.text}
        </div>
      )}

      {error && (
        <div style={{
          background: 'rgba(239,68,68,0.12)',
          border: '1px solid rgba(239,68,68,0.4)',
          color: '#b91c1c',
          borderRadius: 8,
          padding: '12px 16px',
          marginBottom: '1rem',
          fontSize: 14,
        }}>
          {error}
        </div>
      )}

      {/* Lookup Card */}
      <div style={cardStyle}>
        <h2 style={{ fontSize: '1.1rem', fontWeight: 700, marginBottom: '1rem', color: '#111827' }}>
          <AppIcon name="search" /> Lookup Subscription
        </h2>
        <form onSubmit={handleLookup} className="superadmin-billing-lookup">
          <div>
            <label style={labelStyle}>Admin Email</label>
            <input
              type="email"
              required
              value={lookupEmail}
              onChange={e => setLookupEmail(e.target.value)}
              placeholder="admin@client.com"
              style={inputStyle}
            />
          </div>
          <button
            type="submit"
            disabled={formBusy}
            style={{
              background: 'linear-gradient(135deg, #6366f1, #8b5cf6)',
              border: 'none',
              borderRadius: 8,
              color: '#fff',
              cursor: 'pointer',
              fontSize: 14,
              fontWeight: 600,
              padding: '10px 20px',
              whiteSpace: 'nowrap',
            }}
          >
            {lookupLoading ? 'Searching...' : 'Lookup'}
          </button>
        </form>

        {subscription && (
          <div style={{
            marginTop: '1rem',
            padding: '1rem',
            background: '#f9fafb',
            borderRadius: 8,
            border: '1px solid #e5e7eb',
          }}>
            <div className="superadmin-billing-overview">
              <div>
                <span style={{ fontSize: 12, color: '#6b7280' }}>Admin Email</span>
                <div style={{ fontWeight: 600, fontSize: 14 }}>{subscriptionEditEmail(subscription) || 'Owner unavailable'}</div>
              </div>
              <div>
                <span style={{ fontSize: 12, color: '#6b7280' }}>Plan</span>
                <div style={{ fontWeight: 600, fontSize: 14 }}>{subscription.plan}</div>
              </div>
              <div>
                <span style={{ fontSize: 12, color: '#6b7280' }}>Status</span>
                <div style={{ fontWeight: 600, fontSize: 14 }}>
                  <span style={{
                    display: 'inline-block',
                    padding: '2px 8px',
                    borderRadius: 12,
                    fontSize: 12,
                    background: subscription.status === 'active' ? '#dcfce7' : subscription.status === 'expired' ? '#fee2e2' : '#fef3c7',
                    color: subscription.status === 'active' ? '#166534' : subscription.status === 'expired' ? '#991b1b' : '#92400e',
                  }}>
                    {subscription.status}
                  </span>
                </div>
              </div>
              <div>
                <span style={{ fontSize: 12, color: '#6b7280' }}>Expires At</span>
                <div style={{ fontWeight: 600, fontSize: 14 }}>{new Date(subscription.expires_at).toLocaleString()}</div>
              </div>
              {subscription.plan !== 'manual' && (
                <div>
                  <span style={{ fontSize: 12, color: '#6b7280' }}>Minutes</span>
                  <div style={{ fontWeight: 600, fontSize: 14 }}>{subscription.minutes_available || 0}</div>
                </div>
              )}
              <div>
                <span style={{ fontSize: 12, color: '#6b7280' }}>Last Login</span>
                <div style={{ fontWeight: 600, fontSize: 14 }}>{formatLastLogin(subscription.last_login_at)}</div>
              </div>
            </div>
          </div>
        )}
      </div>

      {/* Create / Update Card */}
      <div style={cardStyle}>
        <h2 style={{ fontSize: '1.1rem', fontWeight: 700, marginBottom: '1rem', color: '#111827' }}>
          <AppIcon name="edit" /> Create or Update Subscription
        </h2>
        <form onSubmit={handleCreateOrUpdate}>
          <div className="superadmin-billing-fields">
            <div>
              <label style={labelStyle}>Admin Email *</label>
              <input
                type="email"
                required
                value={email}
                onChange={e => setEmail(e.target.value)}
                placeholder="admin@client.com"
                style={inputStyle}
              />
            </div>
            <div>
              <label htmlFor="billing-expiry" style={labelStyle}>Expiration Date *</label>
              <input
                id="billing-expiry"
                type="datetime-local"
                required
                value={expiry.input}
                onChange={e => setExpiry({ input: e.target.value })}
                style={inputStyle}
              />
            </div>
            <div>
              <label style={labelStyle}>Plan</label>
              <AppSelect aria-label="Plan" value={plan} options={planOptions} onChange={setPlan} />
            </div>
            {plan === 'manual' && <div><label style={labelStyle}>Balance</label><div>Unlimited manual calls</div></div>}
            {plan !== 'manual' && (
              <div>
                <label style={labelStyle}>Set balance in minutes (optional)</label>
                <input
                  type="number"
                  min="0"
                  max="1000000"
                  step="1"
                  value={minutes}
                  onChange={e => setMinutes(e.target.value)}
                  placeholder="Leave unchanged"
                  style={inputStyle}
                />
              </div>
            )}
          </div>

          <div style={{ marginBottom: 16 }}>
            <label style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: 'pointer', fontSize: 14, color: '#374151' }}>
              <input
                type="checkbox"
                checked={isActive}
                onChange={e => setIsActive(e.target.checked)}
              />
              Active
            </label>
          </div>

          <button
            type="submit"
            disabled={formBusy}
            style={{
              background: 'linear-gradient(135deg, #10b981, #059669)',
              border: 'none',
              borderRadius: 8,
              color: '#fff',
              cursor: 'pointer',
              fontSize: 14,
              fontWeight: 600,
              padding: '12px 24px',
            }}
          >
            {loading ? 'Saving...' : 'Save Subscription'}
          </button>
        </form>
      </div>

      {/* All Subscriptions */}
      <div style={cardStyle}>
        <h2 style={{ fontSize: '1.1rem', fontWeight: 700, marginBottom: '1rem', color: '#111827' }}>
          All Subscriptions
        </h2>
        <div style={{ marginBottom: '1rem' }}>
          <Input.Search
            aria-label="Search subscriptions by email"
            placeholder="Search by email"
            allowClear
            maxLength={100}
            onSearch={value => {
              setError(null);
              setPage(1);
              setSearchQuery(value.trim());
            }}
          />
        </div>
        {listLoading ? (
          <div style={{ textAlign: 'center', padding: '1rem', color: '#6b7280' }}>Loading...</div>
        ) : (
          <div style={{ overflowX: 'auto' }}>
            <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: 14 }}>
              <thead>
                <tr style={{ borderBottom: '1px solid #e5e7eb', textAlign: 'left' }}>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Billing email</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Ownership</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Plan</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Status</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Minutes</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Last Login</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Expires At</th>
                  <th style={{ padding: '10px 8px', color: '#374151', fontWeight: 600 }}>Actions</th>
                </tr>
              </thead>
              <tbody>
                {subscriptions
                  .map(s => (
                    <tr key={s.admin_email} style={{ borderBottom: '1px solid #f3f4f6' }}>
                      <td style={{ padding: '10px 8px' }}>{s.billing_contact_email || s.admin_email}</td>
                      <td style={{ padding: '10px 8px' }}>
                        {s.owner_linked
                          ? <>Org #{s.org_id} / Admin #{s.admin_user_id}<br />{s.owner_email || 'Owner unavailable'}</>
                          : 'Legacy / needs review'}
                      </td>
                      <td style={{ padding: '10px 8px', textTransform: 'capitalize' }}>{s.plan}</td>
                      <td style={{ padding: '10px 8px' }}>
                        <span style={{
                          display: 'inline-block',
                          padding: '2px 8px',
                          borderRadius: 12,
                          fontSize: 12,
                          fontWeight: 600,
                          background: s.status === 'active' ? '#dcfce7' : s.status === 'expired' ? '#fee2e2' : '#fef3c7',
                          color: s.status === 'active' ? '#166534' : s.status === 'expired' ? '#991b1b' : '#92400e',
                        }}>
                          {s.status}
                        </span>
                      </td>
                      <td style={{ padding: '10px 8px' }}>{s.plan === 'manual' ? 'Unlimited' : (s.minutes_available || 0)}</td>
                      <td style={{ padding: '10px 8px', whiteSpace: 'nowrap' }}>{formatLastLogin(s.last_login_at)}</td>
                      <td style={{ padding: '10px 8px' }}>{new Date(s.expires_at).toLocaleString()}</td>
                      <td style={{ padding: '10px 8px' }}>
                        <button
                          disabled={formBusy || !subscriptionEditEmail(s)}
                          onClick={() => {
                            loadSubscription(s);
                            window.scrollTo({ top: 0, behavior: 'smooth' });
                          }}
                          style={{
                            background: 'rgba(99,102,241,0.08)',
                            border: '1px solid rgba(99,102,241,0.3)',
                            color: '#6366f1',
                            borderRadius: 6,
                            padding: '4px 10px',
                            cursor: 'pointer',
                            fontSize: 12,
                            fontWeight: 600,
                          }}
                        >
                          Edit
                        </button>
                        {!s.owner_linked && s.id > 0 && s.org_id > 0 && s.admin_user_id > 0 && (
                          <Button size="small" style={{ marginInlineStart: 8 }} onClick={() => setOwnerReview(s)}>Link owner</Button>
                        )}
                      </td>
                    </tr>
                  ))}
                {subscriptions.length === 0 && (
                  <tr>
                    <td colSpan={8} style={{ padding: '20px 8px', textAlign: 'center', color: '#6b7280' }}>
                      {searchQuery ? 'No subscriptions match your search.' : 'No subscriptions found.'}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <Space style={{ marginBottom: '1rem' }}>
        <Button disabled={listLoading || page === 1} onClick={() => setPage(value => value - 1)}>Previous</Button>
        <span>Page {page}</span>
        <Button disabled={listLoading || !hasNext} onClick={() => setPage(value => value + 1)}>Next</Button>
      </Space>

      {ownerReview && <BillingOwnerReview subscription={ownerReview} apiFetch={apiFetch}
        onClose={() => setOwnerReview(null)} onSaved={() => { setOwnerReview(null); setRefresh(n => n + 1); }} />}
      {/* Instructions */}
      <div style={{ ...cardStyle, background: '#f9fafb' }}>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, marginBottom: 8, color: '#111827' }}>How it works</h3>
        <ul style={{ margin: 0, paddingLeft: 18, color: '#4b5563', fontSize: 14, lineHeight: 1.6 }}>
          <li>Admins without a subscription will be blocked at login.</li>
          <li>Admins with an expired subscription will see a renewal prompt.</li>
          <li>Trial signups receive 100 starting minutes.</li>
          <li>Use the <strong>Lookup</strong> form to check an admin's current status.</li>
          <li>Use the <strong>Create/Update</strong> form to set expiry, plan, status, and minutes.</li>
        </ul>
      </div>
    </div>
  );
}

function BillingOwnerReview({ subscription, apiFetch, onClose, onSaved }) {
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  async function linkOwner() {
    setBusy(true);
    setError('');
    try {
      const res = await apiFetch(`${API_URL}/admin/subscriptions/${subscription.id}/reconcile`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ password, org_id: subscription.org_id, admin_user_id: subscription.admin_user_id }),
      });
      const result = await res.json();
      if (!res.ok) throw Error(result.error || 'Could not link billing owner.');
      onSaved();
    } catch (err) {
      setError(err.message);
    } finally {
      setPassword('');
      setBusy(false);
    }
  }
  return <Modal open title="Link billing owner" onCancel={busy ? undefined : onClose} onOk={linkOwner}
    okText="Confirm owner" confirmLoading={busy} okButtonProps={{ disabled: !password }} cancelButtonProps={{ disabled: busy }}>
    <Space direction="vertical" style={{ display: 'flex' }}>
      {error && <Alert type="error" message={error} showIcon />}
      <p>Subscription #{subscription.id}: {subscription.owner_email || subscription.admin_email} (admin #{subscription.admin_user_id}, organization #{subscription.org_id})</p>
      <Input.Password aria-label="Your current password" placeholder="Your current password" autoComplete="current-password"
        value={password} disabled={busy} onChange={e => setPassword(e.target.value)} />
    </Space>
  </Modal>;
}
