import { Alert, Button, Checkbox, Input, Modal, Popconfirm, Select, Space, Table, Tag } from 'antd';
import { useEffect, useState } from 'react';
import { API_URL } from '../constants/api';
import { formatLastLogin } from '../utils/dateFormat';
import SuperAdminOrganizationEditor from './SuperAdminOrganizationEditor';

export default function SuperAdminOrganizations({ apiFetch }) {
  const [query, setQuery] = useState({ search: '', cursors: [0] });
  const [result, setResult] = useState(null);
  const [error, setError] = useState('');
  const [org, setOrg] = useState(null);
  const [preview, setPreview] = useState(null);
  const [previewError, setPreviewError] = useState('');
  const [actionError, setActionError] = useState('');
  const [updating, setUpdating] = useState(null);
  const [adminOrg, setAdminOrg] = useState(null);
  const [editor, setEditor] = useState(null);

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({ search: query.search });
    const before = query.cursors.at(-1);
    if (before) params.set('before', before);
    apiFetch(`${API_URL}/admin/organizations?${params}`, { signal: controller.signal })
      .then(async res => {
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || 'Could not load organizations.');
        if (!controller.signal.aborted) setResult({ query, data });
      })
      .catch(err => {
        if (!controller.signal.aborted) setError(err.message);
      });
    return () => controller.abort();
  }, [apiFetch, query]);

  useEffect(() => {
    if (!org) return;
    const controller = new AbortController();
    apiFetch(`${API_URL}/admin/organizations/${org.id}/deletion-preview`, { signal: controller.signal })
      .then(async res => {
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || 'Could not load preview.');
        if (!controller.signal.aborted) setPreview(data);
      })
      .catch(err => {
        if (!controller.signal.aborted) setPreviewError(err.message);
      });
    return () => controller.abort();
  }, [apiFetch, org]);

  function changeQuery(next) {
    setError('');
    setQuery(next);
  }

  async function changeSuspension(row) {
    setUpdating(row.id);
    setActionError('');
    try {
      const res = await apiFetch(`${API_URL}/admin/organizations/${row.id}/suspension`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ suspended: !row.suspended }),
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || 'Could not update organization status.');
      setResult(current => current && ({
        ...current,
        data: { ...current.data, organizations: current.data.organizations.map(org => org.id === row.id ? { ...org, suspended: data.suspended } : org) },
      }));
    } catch (err) {
      setActionError(err.message);
    } finally {
      setUpdating(null);
    }
  }

  const data = result?.query === query ? result.data : null;
  const columns = [
    { title: 'Organization', dataIndex: 'name', render: (name, row) =>
      <Button type="link" size="small" onClick={() => setEditor(row)}>{name}</Button> },
    { title: 'ID', dataIndex: 'id' },
    { title: 'Status', render: (_, row) => <Tag color={row.retiring ? 'volcano' : row.suspended ? 'orange' : 'green'}>
      {row.retiring ? 'Retirement pending' : row.suspended ? 'Suspended' : 'Active'}
    </Tag> },
    { title: 'Members', dataIndex: 'members', align: 'right' },
    { title: 'Active admins', dataIndex: 'active_admins', align: 'right' },
    {
      title: 'Credit balance', dataIndex: 'balance_paise', align: 'right',
      render: paise => new Intl.NumberFormat('en-IN', { style: 'currency', currency: 'INR' }).format(paise / 100),
    },
    { title: 'Last login', dataIndex: 'last_login_at', render: value => formatLastLogin(value) },
    {
      title: 'Actions', key: 'actions',
      render: (_, row) => <Space wrap>
        <Button size="small" onClick={() => {
        setPreview(null);
        setPreviewError('');
        setOrg(row);
        }}>Preview deletion</Button>
        <Button size="small" onClick={() => setAdminOrg(row)}>Manage admins</Button>

        <Popconfirm title={row.suspended ? `Reactivate ${row.name}?` : `Suspend ${row.name}?`} onConfirm={() => changeSuspension(row)}>
          <Button size="small" danger={!row.suspended} loading={updating === row.id} disabled={updating !== null || row.retiring}>
            {row.suspended ? 'Reactivate' : 'Suspend'}
          </Button>
        </Popconfirm>
      </Space>,
    },
  ];

  return <Space direction="vertical" size="middle" style={{ display: 'flex' }}>
    <Space wrap>
      <Input.Search
      aria-label="Search organizations"
      placeholder="Organization name, ID, or member email"
      allowClear
      maxLength={100}
      onSearch={value => changeQuery({ search: value.trim(), cursors: [0] })}
      style={{ maxWidth: 420 }}
      />
      <Button type="primary" onClick={() => setEditor({})}>Create organization</Button>
    </Space>
    {error && <Alert type="error" message={error} showIcon />}
    {actionError && <Alert type="error" message={actionError} showIcon />}
    <Table rowKey="id" size="small" columns={columns} dataSource={data?.organizations ?? []} loading={!data && !error} pagination={false} scroll={{ x: 780 }} />
    <Space>
      <Button disabled={query.cursors.length === 1} onClick={() => changeQuery({ ...query, cursors: query.cursors.slice(0, -1) })}>Previous</Button>
      <Button disabled={!data?.next_before} onClick={() => changeQuery({ ...query, cursors: [...query.cursors, data.next_before] })}>Next</Button>
    </Space>
    <Modal open={Boolean(org)} title={org ? `Deletion preview: ${org.name}` : ''} onCancel={() => setOrg(null)} footer={null}>
      {previewError ? <Alert type="error" message={previewError} showIcon /> : !preview ? <p role="status">Loading preview…</p> : <>
        <dl style={{ display: 'grid', gridTemplateColumns: '1fr auto', gap: 8 }}>
          {Object.entries({ Members: preview.members, Subscriptions: preview.subscriptions, Leads: preview.leads, Campaigns: preview.campaigns, Transcripts: preview.transcripts })
            .map(([label, value]) => <Pair key={label} label={label} value={value} />)}
        </dl>
        <Alert type="info" message="Read-only preview. Counts cover the listed database records only." showIcon />
      </>}
    </Modal>
    {adminOrg && <AdminAccessModal org={adminOrg} apiFetch={apiFetch} onClose={() => setAdminOrg(null)} onRevoked={() => {
      setAdminOrg(null);
      changeQuery({ ...query });
    }} />}
    {editor && <SuperAdminOrganizationEditor key={editor.id || 'new'} org={editor} apiFetch={apiFetch}
      onClose={() => setEditor(null)} onSaved={() => { setEditor(null); changeQuery({ ...query, cursors: [0] }); }} />}
  </Space>;
}

function AdminAccessModal({ org, apiFetch, onClose, onRevoked }) {
  const [admins, setAdmins] = useState(null);
  const [userID, setUserID] = useState(null);
  const [replacement, setReplacement] = useState(null);
  const [mode, setMode] = useState('Revoke access');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [username, setUsername] = useState('');
  const [sendInvitation, setSendInvitation] = useState(true);
  const [adminPassword, setAdminPassword] = useState('');
  const [confirmDelete, setConfirmDelete] = useState(false);
  useEffect(() => {
    const controller = new AbortController();
    apiFetch(`${API_URL}/admin/organizations/${org.id}/admins`, { signal: controller.signal })
      .then(async res => {
        const data = await res.json();
        if (!res.ok) throw new Error(data.error || 'Could not load admins.');
        if (!controller.signal.aborted) setAdmins(data);
      })
      .catch(err => { if (!controller.signal.aborted) setError(err.message); });
    return () => controller.abort();
  }, [apiFetch, org.id]);

  const transferring = mode === 'Transfer billing';
  const resetting = mode === 'Reset link';
  const inviting = mode === 'Add admin';
  const usernameInvalid = Boolean(username.trim()) && !/^[a-z][a-z0-9._-]{2,31}$/.test(username.trim().toLowerCase());
  const renaming = mode === 'Edit name';
  const deleting = mode === 'Delete admin';
  const selectedAdmin = admins?.find(admin => admin.id === userID);
  const restoring = mode === 'Restore access';
  const revokingSessions = mode === 'Revoke sessions';
  const needsSecondAdmin = transferring || mode === 'Revoke access' || (deleting && selectedAdmin && !selectedAdmin.inactive);
  async function submit() {
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const action = resetting ? 'send-password-reset' : transferring ? 'transfer-billing' :
        restoring ? 'restore-access' : revokingSessions ? 'revoke-sessions' : 'revoke-access';
      const target = inviting ? 'invite' : (renaming || deleting) ? userID : `${userID}/${action}`;
      const res = await apiFetch(`${API_URL}/admin/organizations/${org.id}/admins/${target}`, {
        method: deleting ? 'DELETE' : renaming ? 'PATCH' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          password,
          ...(transferring && { replacement_admin_id: replacement }),
          ...((inviting || renaming) && { name: name.trim() }),
          ...(inviting && { email: email.trim(), username: username.trim().toLowerCase(), send_invitation: sendInvitation, ...(!sendInvitation && { admin_password: adminPassword }) }),
        }),
      });
      const data = await res.json();
      if (!res.ok) throw new Error(data.error || 'Could not update admin.');
      if (resetting || (inviting && sendInvitation) || revokingSessions) {
        setNotice(resetting ? 'Reset link sent to the selected admin’s registered email address.' :
          revokingSessions ? 'Sessions revoked. The admin must sign in again.' : 'Invitation sent.');
      } else {
        onRevoked();
      }
    } catch (err) {
      setError(err.message);
    } finally {
      setPassword('');
      setAdminPassword('');
      setBusy(false);
    }
  }

  return <Modal open title={`Manage admins: ${org.name}`} onCancel={busy ? undefined : onClose}
    onOk={submit} confirmLoading={busy} cancelButtonProps={{ disabled: busy }}
    okText={resetting ? 'Send reset link' : inviting ? (sendInvitation ? 'Send invitation' : 'Create admin') : renaming ? 'Save name' : mode}
    okButtonProps={{
      danger: mode === 'Revoke access' || revokingSessions || deleting,
      disabled: !password || (!inviting && !userID) || (needsSecondAdmin && org.active_admins < 2)
        || (transferring && !replacement) || ((inviting || renaming) && !name.trim()) || (inviting && ((!sendInvitation && !adminPassword) || !email.trim() || usernameInvalid || org.suspended))
        || (restoring && org.suspended) || (deleting && (!confirmDelete || selectedAdmin?.has_live_subscription)),
    }}>
    <Space direction="vertical" style={{ display: 'flex' }}>
      <Select aria-label="Admin action" style={{ width: '100%' }}
        options={['Revoke access', 'Restore access', 'Revoke sessions', 'Transfer billing', 'Reset link', 'Add admin', 'Edit name', 'Delete admin'].map(value => ({ value }))}
        value={mode} disabled={busy} onChange={value => {
        setMode(value);
        setConfirmDelete(false);
        setUsername('');
        setAdminPassword('');
        setSendInvitation(true);
        setUserID(null);
        setReplacement(null);
        setPassword('');
        setError('');
        setNotice('');
        setName('');
        setEmail('');
      }} />
      {error && <Alert type="error" message={error} showIcon />}
      {notice && <Alert type="success" message={notice} showIcon />}
      {(needsSecondAdmin || deleting) && org.active_admins < 2 && <Alert type="info" message="The organization must retain an active admin." />}
      {inviting && org.suspended && <Alert type="info" message="Invitations are unavailable while the organization is suspended." />}
      {restoring && org.suspended && <Alert type="info" message="Reactivate the organization before restoring admin access." />}
      {!inviting && <Select virtual={false} aria-label={resetting ? 'Admin to email' : transferring ? 'Current billing admin' : renaming ? 'Admin to edit' : 'Select an admin'}
        placeholder={transferring ? 'Current billing admin' : 'Select an admin'} value={userID}
        loading={admins === null && !error} disabled={busy}
        onChange={id => {
          setUserID(id); setReplacement(null); setNotice(''); setConfirmDelete(false);
          if (renaming) setName(admins.find(admin => admin.id === id)?.full_name || '');
        }} style={{ width: '100%' }}
        options={(admins ?? []).filter(admin => deleting || Boolean(admin.inactive) === restoring).map(admin => ({
          value: admin.id,
          label: admin.has_live_subscription ? `${admin.email}${admin.username ? ` · ${admin.username}` : ''} (active subscription)` : `${admin.email}${admin.username ? ` · ${admin.username}` : ''}`,
          disabled: deleting ? admin.has_live_subscription || (!admin.inactive && org.active_admins < 2) : needsSecondAdmin && (transferring ? !admin.has_live_subscription : admin.has_live_subscription),
        }))} />}
      {(inviting || renaming) && <Input aria-label="Display name" placeholder="Display name" maxLength={120}
        disabled={busy} value={name} onChange={e => { setName(e.target.value); setNotice(''); }} />}
      {inviting && <Input aria-label="Username (optional)" placeholder="Username (optional)" autoComplete="off" maxLength={32}
        status={usernameInvalid ? 'error' : undefined} aria-invalid={usernameInvalid}
        aria-describedby={usernameInvalid ? 'admin-username-error' : undefined}
        disabled={busy} value={username} onChange={e => { setUsername(e.target.value); setNotice(''); }} />}
      {inviting && usernameInvalid && <div id="admin-username-error" role="alert" style={{ color: '#dc2626', fontSize: 12 }}>
        Start with a letter and use only letters, numbers, ., _ or -.
      </div>}
      {inviting && <Input aria-label="Admin email" placeholder="Admin email" type="email" maxLength={254}
        disabled={busy} value={email} onChange={e => { setEmail(e.target.value); setNotice(''); }} />}
      {inviting && <Checkbox checked={sendInvitation} disabled={busy} onChange={e => {
        setSendInvitation(e.target.checked); setAdminPassword(''); setError(''); setNotice('');
      }}>Send invitation</Checkbox>}
      {inviting && !sendInvitation && <Input.Password aria-label="New admin password" placeholder="New admin password"
        autoComplete="new-password" value={adminPassword} disabled={busy} maxLength={128}
        onChange={e => setAdminPassword(e.target.value)} />}
      {transferring && <Select virtual={false} aria-label="Replacement admin" placeholder="Replacement admin"
        value={replacement} disabled={busy || !userID} onChange={setReplacement} style={{ width: '100%' }}
        options={(admins ?? []).filter(admin => admin.id !== userID && !admin.inactive).map(admin => ({
          value: admin.id,
          label: admin.has_subscription ? `${admin.email} (subscription exists)` : admin.email,
          disabled: admin.has_subscription,
        }))} />}
      {deleting && selectedAdmin && <>
        <Alert type="warning" showIcon message={`Permanently delete ${selectedAdmin.email} from ${org.name}?`}
          description="This removes the admin login and cannot be undone. Organization data and billing history are retained. Transfer any active subscription and resolve personal provider accounts first." />
        <Checkbox checked={confirmDelete} disabled={busy} onChange={e => setConfirmDelete(e.target.checked)}>
          I understand this cannot be undone
        </Checkbox>
      </>}
      <Input.Password aria-label="Your current password" placeholder="Your current password" autoComplete="current-password"
        value={password} disabled={busy} onChange={e => setPassword(e.target.value)} />
      <p>{resetting ? 'Emails a one-hour reset link. The password stays unchanged until the admin uses it.' :
        transferring ? 'Moves the active plan to the replacement admin. Organization credits stay unchanged.' :
          inviting && !sendInvitation ? 'Creates the admin with the password you set, without sending an email. Organization subscription requirements still apply.' :
          inviting ? 'Sending again replaces the pending invitation. The recipient sets their own password. Email login always works; an optional unique username can also be used.' :
          renaming ? 'The sign-in email stays unchanged.' :
          deleting ? 'The last active admin and protected superadmin accounts cannot be deleted.' :
          restoring ? 'Restores the login without reactivating old sessions.' :
          revokingSessions ? 'Signs the admin out without disabling their account.' :
          'Disables this login without deleting shared organization data.'}</p>
    </Space>
  </Modal>;
}

function Pair({ label, value }) {
  return <><dt>{label}</dt><dd style={{ margin: 0 }}>{value}</dd></>;
}
