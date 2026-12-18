import { Alert, Button, ConfigProvider, Input, Modal, Checkbox, Select, Space, Table, Tag, theme } from 'antd';
import { useEffect, useState } from 'react';
import { useAuth } from '../contexts/AuthContext';
import { useTheme } from '../contexts/ThemeContext';
import ExotelAccountsPage from './ExotelAccountsPage';
import { API_URL } from '../constants/api';
import AppIcon from '../components/common/AppIcon';
import './SubscriptionsPage.css';

export default function SuperAdminTataAccounts() {
  const { currentUser, apiFetch } = useAuth();
  const { isDark } = useTheme();
  if (!currentUser?.is_super_admin) return <h2>Access denied</h2>;
  return <ConfigProvider theme={{ algorithm: isDark ? theme.darkAlgorithm : theme.defaultAlgorithm, token: { colorPrimary: '#6366f1', borderRadius: 8 } }}>
    <TataOrganizations apiFetch={apiFetch} />
  </ConfigProvider>;
}

function TataOrganizations({ apiFetch }) {
  const [query, setQuery] = useState({ search: '', status: 'all', cursors: [0], refresh: 0 });
  const [result, setResult] = useState(null);
  const [search, setSearch] = useState('');
  const [accountView, setAccountView] = useState(null);
  const [target, setTarget] = useState(null);
  const [savingLock, setSavingLock] = useState(null);
  const [lockError, setLockError] = useState('');
  const refresh = () => setQuery(current => ({ ...current, refresh: current.refresh + 1 }));
  useEffect(() => {
    const timer = setTimeout(() => setQuery(current => current.search === search.trim()
      ? current : { ...current, search: search.trim(), cursors: [0] }), 300);
    return () => clearTimeout(timer);
  }, [search]);
  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ search: query.search, status: query.status });
    if (query.cursors.at(-1)) params.set('before', query.cursors.at(-1));
    apiFetch(`${API_URL}/admin/tata-organizations?${params}`, { signal: controller.signal })
      .then(async res => {
        const data = await res.json();
        if (!res.ok) throw Error(data.error || 'Could not load organizations.');
        if (!controller.signal.aborted) setResult({ query, data });
      }).catch(e => { if (!controller.signal.aborted) setResult({ query, error: e.message }); });
    return () => controller.abort();
  }, [apiFetch, query]);
  async function changeSetupLock(org, locked) {
    setSavingLock(org.id); setLockError('');
    try {
      const res = await apiFetch(`${API_URL}/admin/organizations/${org.id}/tata-setup-lock`, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ locked }),
      });
      const data = await res.json();
      if (!res.ok) throw Error(data.error || 'Could not update Tata setup access.');
      setResult(current => current?.data ? { ...current, data: { ...current.data,
        organizations: current.data.organizations.map(row => row.id === org.id ? { ...row, tata_setup_locked: data.locked } : row),
      } } : current);
    } catch (e) { setLockError(e.message); } finally { setSavingLock(null); }
  }
  const current = result?.query === query ? result : null;
  const columns = [
    { title: 'Organization', render: (_, org) => <div>
      <details>
        <summary style={{ cursor: 'pointer' }}><strong>{org.name} (#{org.id})</strong></summary>
        {org.admin_emails?.length ? org.admin_emails.map(email => <div key={email} style={{ color: 'var(--text-secondary)', overflowWrap: 'anywhere' }}>{email}</div>) : <div style={{ color: 'var(--text-secondary)' }}>No admin email</div>}
      </details>
      {(org.suspended || org.retiring) && <Tag color="orange">{org.retiring ? 'Retirement pending' : 'Suspended'}</Tag>}
    </div> },
    { title: 'Assigned DIDs', render: (_, org) => org.assigned_dids?.length
      ? <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>{org.assigned_dids.map(did => <Tag key={did} color="green" style={{ margin: 0 }}>{did}</Tag>)}</div>
      : <Tag color={org.assigned ? 'green' : 'default'}>{org.assigned ? 'Assigned' : 'Unassigned'}</Tag> },
    { title: 'Actions', render: (_, org) => <Space wrap>
      <Button size="small" disabled={org.suspended || org.retiring} onClick={() => setTarget(org)}>Assign account</Button>
      <Checkbox checked={org.tata_setup_locked === false} indeterminate={typeof org.tata_setup_locked !== 'boolean'}
        disabled={savingLock !== null || typeof org.tata_setup_locked !== 'boolean'}
        onChange={e => changeSetupLock(org, !e.target.checked)}
        title="Checked: organization admins can configure their own Tata credentials and DIDs. Unchecked: only superadmin can configure Tata setup.">
        Allow own Tata setup
      </Checkbox>
    </Space> },
  ];
  return <section className="superadmin-page" style={{ maxWidth: 1400, margin: '0 auto' }}>
    <div style={{ display: 'flex', justifyContent: 'space-between', gap: 16, flexWrap: 'wrap', marginBottom: 24 }}>
      <div>
        <h1 style={{ margin: '0 0 8px', display: 'flex', alignItems: 'center', gap: 10 }}><AppIcon name="phone" /> Tata Tele Outbound Accounts</h1>
        <p style={{ margin: 0, color: 'var(--text-secondary)' }}>Configure outgoing Tata numbers once, then assign them to organizations.</p>
      </div>
      <Space wrap>
        <Button onClick={() => setAccountView('list')}>Account List</Button>
        <Button type="primary" onClick={() => setAccountView('add')}>+ Add Account</Button>
      </Space>
    </div>
    <Space direction="vertical" size="middle" style={{ display: 'flex' }}>
      <div className="tata-accounts-toolbar">
        <Input className="tata-accounts-search" aria-label="Search organizations by name or admin email"
          prefix={<AppIcon name="search" style={{ color: 'var(--text-secondary)', fontSize: 16 }} />}
          placeholder="Search organizations or admins" allowClear maxLength={200} value={search}
          onChange={e => setSearch(e.target.value)}
          onPressEnter={() => setQuery(current => current.search === search.trim() ? current : { ...current, search: search.trim(), cursors: [0] })} />
        <Select className="tata-accounts-status" aria-label="Filter Tata assignment status" value={query.status}
          onChange={status => setQuery({ ...query, status, cursors: [0] })}
          options={[{ value: 'all', label: 'All assignments' }, { value: 'assigned', label: 'Assigned' }, { value: 'unassigned', label: 'Unassigned' }]} />
      </div>
      <h2 style={{ margin: 0, fontSize: 17 }}>Organizations</h2>
      {lockError && <Alert type="error" message={lockError} showIcon /> }
      {current?.error && <Alert type="error" message={current.error} showIcon />}
      <Table rowKey="id" columns={columns} dataSource={current?.data?.organizations || []} loading={!current} pagination={false}
        scroll={{ x: 560 }} locale={{ emptyText: current?.error ? 'Organization list unavailable' : 'No matching organizations' }} />
      <Space>
        <Button disabled={query.cursors.length === 1} onClick={() => setQuery({ ...query, cursors: query.cursors.slice(0, -1) })}>Previous</Button>
        <Button disabled={!current?.data?.next_before} onClick={() => setQuery({ ...query, cursors: [...query.cursors, current.data.next_before] })}>Next</Button>
      </Space>
    </Space>
    <Modal open={Boolean(accountView)} title={accountView === 'add' ? 'Add Tata outgoing account' : 'Tata account list'} width={1000}
      footer={null} onCancel={() => { setAccountView(null); refresh(); }} destroyOnHidden>
      {accountView && <ExotelAccountsPage key={accountView} central embedded showAccountList={accountView === 'list'}
        tourFormMode={accountView === 'add' ? 'tata' : null} onFormClose={accountView === 'add' ? () => setAccountView(null) : null} onSaved={() => { if (accountView === 'add') setAccountView(null); refresh(); }} />}
    </Modal>
    {target && <AssignToOrganization organization={target} apiFetch={apiFetch} onClose={() => setTarget(null)} onSaved={() => { setTarget(null); refresh(); }} />}
  </section>;
}

function AssignToOrganization({ organization, apiFetch, onClose, onSaved }) {
  const [accounts, setAccounts] = useState(null);
  const [selectedIDs, setSelectedIDs] = useState([]);
  const [originalIDs, setOriginalIDs] = useState([]);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    apiFetch(`${API_URL}/admin/organizations/${organization.id}/tata-accounts`, { signal: controller.signal }).then(async res => {
      const data = await res.json();
      if (!res.ok) throw Error(data.error || 'Could not load accounts.');
      if (!controller.signal.aborted) {
        const selected = data.accounts.filter(account => account.assigned).map(account => account.id);
        setAccounts(data.accounts); setSelectedIDs(selected); setOriginalIDs(selected);
      }
    }).catch(e => { if (!controller.signal.aborted) setError(e.message); });
    return () => controller.abort();
  }, [apiFetch, organization.id]);
  const changed = selectedIDs.length !== originalIDs.length || selectedIDs.some(id => !originalIDs.includes(id));
  async function save() {
    setBusy(true); setError('');
    try {
      const res = await apiFetch(`${API_URL}/admin/organizations/${organization.id}/tata-accounts`, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ account_ids: selectedIDs, expected_account_ids: originalIDs }),
      });
      const data = await res.json();
      if (!res.ok) throw Error(data.error || 'Could not apply accounts.');
      onSaved();
    } catch (e) { setError(e.message); } finally { setBusy(false); }
  }
  return <Modal open title="Assign Tata accounts" onCancel={busy ? undefined : onClose} onOk={save} okText="Apply"
    confirmLoading={busy} okButtonProps={{ disabled: !accounts || !changed }} cancelButtonProps={{ disabled: busy }}>
    <Space direction="vertical" style={{ display: 'flex' }}>
      <p>Assign to: <strong>{organization.name} (#{organization.id})</strong></p>
      {error && <Alert type="error" showIcon message={error} />}
      {!accounts && !error && <p role="status">Loading accounts…</p>}
      <Checkbox.Group aria-label="Tata accounts" value={selectedIDs} onChange={setSelectedIDs} style={{ width: '100%' }}>
        <Space direction="vertical" size={8} style={{ display: 'flex', width: '100%', maxHeight: 320, overflowY: 'auto' }}>
          {(accounts || []).map(account => <Checkbox key={account.id} value={account.id} disabled={busy} style={{
            margin: 0, padding: '12px 14px', border: '1px solid var(--border)', borderRadius: 8,
            background: selectedIDs.includes(account.id) ? 'rgba(99,102,241,0.06)' : 'var(--surface-raised)',
          }}>
            <span style={{ display: 'inline-flex', flexDirection: 'column', gap: 4 }}>
              <strong>{account.name}</strong>
              <span style={{ color: 'var(--text-secondary)', fontSize: 13 }}>DID: {account.caller_id}</span>
            </span>
          </Checkbox>)}
        </Space>
      </Checkbox.Group>
      {accounts?.length === 0 && <p>No Tata accounts added.</p>}
    </Space>
  </Modal>;
}
