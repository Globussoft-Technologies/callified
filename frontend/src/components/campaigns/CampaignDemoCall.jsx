import React, { useEffect, useRef, useState } from 'react';
import { Alert, Button, Modal, Space, Typography } from 'antd';
import { ExperimentOutlined, PhoneOutlined } from '@ant-design/icons';
import { useAuth } from '../../contexts/AuthContext';
import AuthAudio from '../AuthAudio';

// Campaign demos use the isolated API session; never pass lead IDs or upload recordings.
export default function CampaignDemoCall({ campaign, disabled }) {
  const { apiFetch } = useAuth();
  const [open, setOpen] = useState(false);
  const [phase, setPhase] = useState('idle');
  const [error, setError] = useState('');
  const [transcript, setTranscript] = useState([]);
  const [result, setResult] = useState(null);
  const [resultUrl, setResultUrl] = useState('');
  const resources = useRef({});
  const generation = useRef(0);
  const busy = ['connecting', 'active', 'processing'].includes(phase);

  const release = (stop = true) => {
    const r = resources.current;
    resources.current = {};
    clearTimeout(r.timeout);
    r.stream?.getTracks().forEach(track => track.stop());
    r.processor?.disconnect();
    r.source?.disconnect();
    if (r.context) r.context.close().catch(() => {});
    if (r.ws) {
      r.ws.onclose = null;
      if (stop && r.ws.readyState === WebSocket.OPEN) r.ws.send(JSON.stringify({ event: 'stop' }));
      if (r.ws.readyState === WebSocket.CONNECTING) r.ws.onopen = () => r.ws.close();
      else r.ws.close();
    }
  };
  useEffect(() => () => { generation.current++; release(); }, []);

  const results = async (url, id) => {
    setPhase('processing');
    try {
      for (let attempt = 0; attempt < 60 && generation.current === id; attempt++) {
        const response = await apiFetch(url);
        const data = await response.json();
        if (generation.current !== id) return;
        if (!response.ok) throw new Error(data.error || 'Could not retrieve demo results.');
        if (data.ready) { setResult(data); setPhase('finished'); return; }
        if (['failed', 'expired'].includes(data.status)) throw new Error(data.error || 'Demo could not be completed.');
        await new Promise(resolve => setTimeout(resolve, 2000));
      }
      if (generation.current === id) throw new Error('Results are taking longer than expected. Try checking again.');
    } catch (e) {
      if (generation.current === id) { setError(e.message); setPhase('finished'); }
    }
  };

  const end = () => {
    const url = resources.current.resultUrl;
    const id = generation.current;
    release();
    if (url) results(url, id);
    else setPhase('idle');
  };

  const start = async () => {
    const id = ++generation.current;
    setError(''); setResult(null); setResultUrl(''); setTranscript([]); setPhase('connecting');
    try {
      if (!navigator.mediaDevices?.getUserMedia) throw new Error('Microphone access requires HTTPS and a supported browser.');
      const stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
      if (generation.current !== id) { stream.getTracks().forEach(t => t.stop()); return; }
      resources.current.stream = stream;
      const context = new (window.AudioContext || window.webkitAudioContext)({ sampleRate: 8000 });
      resources.current.context = context;
      await context.resume();
      if (generation.current !== id) return;
      const response = await apiFetch('/api/manual-call', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ campaign_id: campaign.id, mode: 'web-sim' }),
      });
      const session = await response.json();
      if (generation.current !== id) return;
      if (!response.ok) throw new Error(session.error || 'Could not start demo call.');
      setResultUrl(session.result_url);
      const url = new URL(session.media_stream_url, window.location.origin);
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
      const ws = new WebSocket(url);
      Object.assign(resources.current, { ws, resultUrl: session.result_url });
      let nextTime = context.currentTime;
      const playing = new Set();
      const fail = message => {
        if (generation.current !== id) return;
        release(); setError(message); setPhase('finished');
      };
      resources.current.timeout = setTimeout(() => fail('Connection timed out. Please try again.'), 20000);
      ws.onopen = () => {
        clearTimeout(resources.current.timeout);
        setPhase('active');
        ws.send(JSON.stringify({ event: 'start', start: { stream_sid: session.stream_sid } }));
        const source = context.createMediaStreamSource(stream);
        const processor = context.createScriptProcessor(2048, 1, 1);
        Object.assign(resources.current, { source, processor });
        source.connect(processor); processor.connect(context.destination);
        processor.onaudioprocess = event => {
          if (ws.readyState !== WebSocket.OPEN) return;
          const input = event.inputBuffer.getChannelData(0);
          // Resample if the browser did not honor the requested 8 kHz context.
          const ratio = context.sampleRate / 8000;
          const count = Math.floor(input.length / ratio);
          const bytes = new Uint8Array(count * 2);
          const view = new DataView(bytes.buffer);
          for (let i = 0; i < count; i++) {
            const sample = Math.max(-1, Math.min(1, input[Math.floor(i * ratio)]));
            view.setInt16(i * 2, sample * (sample < 0 ? 32768 : 32767), true);
          }
          ws.send(JSON.stringify({ event: 'media', media: { payload: btoa(String.fromCharCode(...bytes)) } }));
        };
      };
      ws.onmessage = event => {
        if (generation.current !== id) return;
        try {
          const data = JSON.parse(event.data);
          const kind = data.type || data.event;
          if (data.error) { fail(typeof data.error === 'string' ? data.error : 'Demo call failed.'); return; }
          if (kind === 'transcript') setTranscript(items => [...items, { role: data.role, text: data.text }]);
          if (kind === 'clear') {
            playing.forEach(node => { try { node.stop(); } catch { /* Already ended. */ } });
            playing.clear(); nextTime = context.currentTime;
          }
          if (kind === 'media' && data.media?.payload) {
            const binary = atob(data.media.payload);
            const bytes = Uint8Array.from(binary, char => char.charCodeAt(0));
            const view = new DataView(bytes.buffer);
            const buffer = context.createBuffer(1, Math.floor(bytes.length / 2), 8000);
            const samples = buffer.getChannelData(0);
            for (let i = 0; i < samples.length; i++) samples[i] = view.getInt16(i * 2, true) / 32768;
            const node = context.createBufferSource(); node.buffer = buffer; node.connect(context.destination);
            playing.add(node); node.onended = () => playing.delete(node);
            nextTime = Math.max(nextTime, context.currentTime); node.start(nextTime); nextTime += buffer.duration;
          }
        } catch { fail('Could not process the call audio. Please try again.'); }
      };
      ws.onerror = () => fail('Could not connect to the demo call.');
      ws.onclose = () => {
        if (generation.current !== id) return;
        release(false); results(session.result_url, id);
      };
    } catch (e) {
      if (generation.current === id) { release(); setError(e.message); setPhase('finished'); }
    }
  };

  const close = () => { generation.current++; release(); setOpen(false); setPhase('idle'); };
  return <>
    <Button icon={<ExperimentOutlined />} disabled={disabled} onClick={() => setOpen(true)}>Demo Call</Button>
    <Modal title={`Demo call · ${campaign.name}`} open={open} onCancel={close} maskClosable={!busy} footer={null} width={640}>
      <Space direction="vertical" style={{ width: '100%' }} size="middle">
        <Typography.Text>Talk to this campaign’s AI using its saved script, voice, and language. Demo calls do not update leads or campaign statistics.</Typography.Text>
        {error && <Alert type="error" showIcon message={error} />}
        <Typography.Text role="status">{({ idle: 'Ready to start', connecting: 'Connecting…', active: 'Call connected — you can speak', processing: 'Preparing transcript and summary…', finished: 'Call ended' })[phase]}</Typography.Text>
        {phase === 'active' ? <Button danger onClick={end}>End demo call</Button> : <Button type="primary" icon={<PhoneOutlined />} loading={phase === 'connecting'} disabled={busy} onClick={start}>Start demo call</Button>}
        {(result?.transcript?.length > 0 || transcript.length > 0) && <div style={{ maxHeight: 260, overflowY: 'auto' }}>
          <Typography.Title level={5}>Transcript</Typography.Title>
          {(result?.transcript?.length ? result.transcript : transcript).map((item, i) => <p key={i}><strong>{['agent', 'ai', 'model'].includes(String(item.role).toLowerCase()) ? 'AI' : 'You'}: </strong>{item.text}</p>)}
        </div>}
        {phase === 'finished' && !result && resultUrl && <Button onClick={() => { setError(''); results(resultUrl, generation.current); }}>Check results again</Button>}
        {result && <>
          <Typography.Title level={5}>Summary</Typography.Title>
          <Typography.Paragraph>{result.summary || 'No summary available.'}</Typography.Paragraph>
          <Typography.Text>Duration: {result.duration_s ?? '—'} seconds · Outcome: {result.call_outcome || '—'}</Typography.Text>
          {result.recording_available && result.recording_url && <AuthAudio src={result.recording_url} />}
        </>}
      </Space>
    </Modal>
  </>;
}
