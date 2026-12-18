import { Alert, Button, Input, Select, Space, Table } from 'antd';
import { useEffect, useState } from 'react';
import { API_URL } from '../constants/api';

const columns = [
  { title: 'When', dataIndex: 'created_at', render: value => new Date(value).toLocaleString() },
  { title: 'Actor', render: (_, row) => row.actor_email || `#${row.actor_id}` },
  { title: 'Organization', render: (_, row) => row.org_id ? `${row.org_name || 'Organization'} (#${row.org_id})` : 'Unassigned' },
  { title: 'Event', dataIndex: 'action', render: action => {
    const [event, ...details] = action.split(':');
    return <>{event.replace(/[_.]/g, ' ')}{details.length ? ` (${details.join(' / ')})` : ''}</>;
  } },
];

export default function SuperAdminAuditHistory({ apiFetch }) {
  const [filter, setFilter] = useState({ category: '', orgID: '', pages: [0] });
  const [result, setResult] = useState(null);
  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams();
    if (filter.orgID) params.set('org_id', filter.orgID);
    if (filter.category) params.set('category', filter.category);
    if (filter.pages.at(-1)) params.set('before', filter.pages.at(-1));
    apiFetch(`${API_URL}/admin/audit-history?${params}`, { signal: controller.signal })
      .then(async response => {
        const body = await response.json();
        if (!response.ok) throw Error(body.error || 'Could not load audit history.');
        if (!controller.signal.aborted) setResult({ filter, body });
      }).catch(error => {
        if (!controller.signal.aborted) setResult({ filter, error: error.message });
      });
    return () => controller.abort();
  }, [apiFetch, filter]);

  const current = result?.filter === filter ? result : null;
  return <Space direction="vertical" size="middle" style={{ display: 'flex' }}>
    <Space wrap>
      <Input.Search aria-label="Filter audit history by organization ID" placeholder="Organization ID" allowClear
        inputMode="numeric" onSearch={value => setFilter({ ...filter, orgID: value.trim(), pages: [0] })} />
      <Select aria-label="Event category" value={filter.category} style={{ width: 160 }}
        onChange={category => setFilter({ ...filter, category, pages: [0] })}
        options={[['', 'All events'], ['organization', 'Organizations'], ['admin', 'Admin access'], ['billing', 'Billing'], ['tata', 'Tata accounts']]
          .map(([value, label]) => ({ value, label }))} />
    </Space>
    {current?.error && <Alert type="error" message={current.error} showIcon />}
    <Table rowKey="id" size="small" columns={columns} dataSource={current?.body?.events || []}
      loading={!current} pagination={false} scroll={{ x: 650 }} />
    <Space>
      <Button disabled={filter.pages.length === 1} onClick={() => setFilter({ ...filter, pages: filter.pages.slice(0, -1) })}>Previous</Button>
      <Button disabled={!current?.body?.next_before} onClick={() => setFilter({ ...filter, pages: [...filter.pages, current.body.next_before] })}>Next</Button>
    </Space>
  </Space>;
}
