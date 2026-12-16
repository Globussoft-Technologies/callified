import { Alert, Button, Checkbox, Descriptions, Input, Modal, Space, Spin } from 'antd';
import { useEffect, useState } from 'react';
import { API_URL } from '../constants/api';

export default function SuperAdminOrganizationEditor({ org, apiFetch, onClose, onSaved }) {
  const url = `${API_URL}/admin/organizations${org.id ? `/${org.id}` : ''}`;
  const [name, setName] = useState(org.name || '');
  const [profile, setProfile] = useState(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [retirement, setRetirement] = useState(false);
  const [purging, setPurging] = useState(false);
  const [verifiedInventory, setVerifiedInventory] = useState(false);
  const [confirmedName, setConfirmedName] = useState('');
  const [reason, setReason] = useState('');
  const [password, setPassword] = useState('');

  useEffect(() => {
    if (!org.id) return;
    const controller = new AbortController();
    apiFetch(url, { signal: controller.signal }).then(async res => {
      const data = await res.json();
      if (!res.ok) throw Error(data.error || 'Could not load organization.');
      if (!controller.signal.aborted) {
        setProfile(data);
        setName(data.name);
      }
    }).catch(e => { if (!controller.signal.aborted) setError(e.message); });
    return () => controller.abort();
  }, [apiFetch, org.id, url]);

  const retiring = Boolean(profile?.retirement_requested_at);
  async function submit() {
    setError('');
    setBusy(true);
    try {
      const res = await apiFetch(purging ? `${url}/purge` : retirement ? `${url}/retirement` : url, {
        method: purging ? 'POST' : retirement ? 'PUT' : org.id ? 'PATCH' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(purging
          ? { name: confirmedName, password, verified_external_inventory: verifiedInventory }
          : retirement ? { name: confirmedName, reason, password, request: !retiring } : { name }),
      });
      const data = await res.json();
      if (!res.ok) throw Error(data.error || 'Could not update organization.');
      onSaved();
    } catch (e) {
      setError(e.message);
    } finally {
      setPassword('');
      setBusy(false);
    }
  }

  const confirming = retirement || purging;
  const title = purging ? 'Permanently delete organization' : retirement ? (retiring ? 'Cancel retirement' : 'Request retirement') : org.id ? `Organization #${org.id}` : 'Create organization';
  return <Modal open title={title} onCancel={busy ? undefined : onClose} onOk={submit}
    confirmLoading={busy} cancelButtonProps={{ disabled: busy }}
    okText={purging ? 'Permanently delete' : retirement ? (retiring ? 'Cancel retirement request' : 'Request retirement') : org.id ? 'Save name' : 'Create organization'}
    okButtonProps={{ danger: purging || (retirement && !retiring), disabled: confirming
      ? confirmedName !== profile?.name || !password || (purging ? !verifiedInventory : !retiring && !reason.trim())
      : !name.trim() || Boolean(org.id && (!profile || retiring || name.trim() === profile.name)) }}>
    <Space direction="vertical" style={{ display: 'flex' }}>
      {error && <Alert type="error" message={error} showIcon />}
      {!confirming && <>
        <Input aria-label="Organization name" placeholder="Organization name" value={name} maxLength={120}
          disabled={busy || retiring || Boolean(org.id && !profile)} onChange={e => setName(e.target.value)} />
        {org.id && !profile && !error && <Spin />}
        {profile && <>
          <Descriptions size="small" column={2} items={[
            ['Members', profile.members], ['Campaigns', profile.campaigns], ['Leads', profile.leads],
            ['Transcripts', profile.transcripts], ['Provider accounts', profile.provider_accounts], ['Subscriptions', profile.subscriptions],
            ['Credit balance', new Intl.NumberFormat('en-IN', { style: 'currency', currency: 'INR' }).format(profile.balance_paise / 100)],
          ].map(([label, children]) => ({ key: label, label, children }))} />
          {retiring && <Alert type="warning" message="Retirement pending" description={profile.retirement_reason} showIcon />}
          <Button danger={!retiring} onClick={() => { setRetirement(true); setError(''); }} disabled={busy}>
            {retiring ? 'Cancel retirement' : 'Request retirement'}
          </Button>
          {retiring && profile.purge_enabled && <Button danger onClick={() => { setPurging(true); setError(''); }} disabled={busy}>
            Permanently delete empty organization
          </Button>}
        </>}
      </>}
      {confirming && <>
        <p id="organization-confirmation-target" style={{ margin: 0, overflowWrap: 'anywhere' }}>
          <strong>{profile.name}</strong><br />
          Organization ID: {org.id}
        </p>
        <Alert type="warning" message={purging ? 'Deletion cannot be undone. A different operator must approve after the 24-hour retirement window.' :
          retiring ? 'The organization stays suspended after cancellation.' :
          'New access and calls will be blocked. Existing data will not be deleted.'} showIcon />
        <Input aria-label="Confirm organization name" aria-describedby="organization-confirmation-target"
          placeholder="Enter exact organization name" value={confirmedName}
          disabled={busy} onChange={e => setConfirmedName(e.target.value)} />
        {retirement && !retiring && <Input.TextArea aria-label="Reason for retirement" placeholder="Reason for retirement" value={reason}
          maxLength={500} autoSize={{ minRows: 2, maxRows: 4 }} disabled={busy} onChange={e => setReason(e.target.value)} />}
        <Input.Password aria-label="Your current password" placeholder="Your current password" autoComplete="current-password"
          value={password} disabled={busy} onChange={e => setPassword(e.target.value)} />
        {purging && <Checkbox checked={verifiedInventory} disabled={busy} onChange={e => setVerifiedInventory(e.target.checked)}>
          I verified that no queued jobs, recordings, uploaded files, or external records remain.
        </Checkbox>}
        <Button type="link" onClick={() => {
          setRetirement(false); setPurging(false); setVerifiedInventory(false); setConfirmedName(''); setPassword(''); setError('');
        }} disabled={busy}>Back to organization</Button>
      </>}
    </Space>
  </Modal>;
}
