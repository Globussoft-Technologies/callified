import React, { useEffect, useRef, useState } from 'react';
import { Alert, Button, Modal } from 'antd';
import { AudioMutedOutlined, AudioOutlined, ExperimentOutlined, LoadingOutlined, PhoneOutlined, CheckCircleOutlined, FileTextOutlined, SoundOutlined } from '@ant-design/icons';
import { useAuth } from '../../contexts/AuthContext';
import AuthAudio from '../AuthAudio';
import './CampaignDemoCall.css';

// Campaign demos use the isolated API session; never pass lead IDs or upload recordings.
export default function CampaignDemoCall({ campaign, disabled }) {
  const { apiFetch } = useAuth();
  const [open, setOpen] = useState(false);
  const [phase, setPhase] = useState('idle');
  const [error, setError] = useState('');
  const [transcript, setTranscript] = useState([]);
  const [result, setResult] = useState(null);
  const [resultUrl, setResultUrl] = useState('');
  const [muted, setMuted] = useState(false);
  const [startedAt, setStartedAt] = useState(null);
  const [elapsed, setElapsed] = useState(0);
  const [resultTab, setResultTab] = useState('analysis');
  const resources = useRef({});
  const generation = useRef(0);
  const busy = ['connecting', 'active', 'processing'].includes(phase);

  useEffect(() => {
    if (phase !== 'active' || !startedAt) return;
    const timer = setInterval(() => setElapsed(Math.floor((Date.now() - startedAt) / 1000)), 1000);
    return () => clearInterval(timer);
  }, [phase, startedAt]);

  const toggleMute = () => {
    const next = !muted;
    resources.current.stream?.getAudioTracks().forEach(track => { track.enabled = !next; });
    setMuted(next);
  };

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
        if (data.ready) { setResult(data); setResultTab('analysis'); setPhase('finished'); return; }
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
    setMuted(false); setElapsed(0); setStartedAt(null);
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
        setStartedAt(Date.now());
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

  const close = () => {
    generation.current++;
    release();
    setOpen(false);
    setPhase('idle');
    setError('');
    setTranscript([]);
    setResult(null);
    setResultUrl('');
    setMuted(false);
    setStartedAt(null);
    setElapsed(0);
    setResultTab('analysis');
  };
  const status = { idle: 'Ready to call', connecting: 'Connecting', active: 'Connected', processing: 'Preparing results', finished: 'Call ended' }[phase];
  const duration = result?.duration_s ?? elapsed;
  const timer = `${String(Math.floor(duration / 60)).padStart(2, '0')}:${String(Math.floor(duration % 60)).padStart(2, '0')}`;
  const turns = result?.transcript?.length ? result.transcript : transcript;
  const conclusion = result?.conclusion || {};
  const label = value => value ? String(value).replaceAll('_', ' ') : 'Not available';
  const details = [
    ['What went well', result?.what_went_well || conclusion.what_went_well, 'positive'],
    ['What could improve', result?.what_went_wrong || conclusion.what_went_wrong, 'improve'],
    ['Outcome explanation', conclusion.failure_reason, ''],
    ['Insights', conclusion.insights, ''],
    ['Prompt improvement', conclusion.prompt_improvement_suggestion, ''],
  ].filter(([, text]) => text && !/^n\/a\b/i.test(text));
  return <>
    <Button className="campaign-demo-trigger" icon={<ExperimentOutlined />} disabled={disabled} onClick={() => setOpen(true)}>Demo Call</Button>
    <Modal className="campaign-demo-modal" title={null} open={open} onCancel={close} mask={{ closable: false }} keyboard={false} footer={null} width={result ? 720 : 480} centered>
      <div className={`campaign-demo ${result ? 'has-results' : ''}`}>
        <header className="campaign-demo-header"><span>DEMO CALL</span><span className={`campaign-demo-status is-${phase}`} role="status"><i />{status}</span></header>
        <div className="campaign-demo-stage">
          <div className={`campaign-demo-avatar ${phase === 'active' ? 'is-active' : ''}`}>
            {phase === 'connecting' || phase === 'processing' ? <LoadingOutlined spin /> : <AudioOutlined />}
          </div>
          <h2>{campaign.name}</h2>
          <span className="campaign-demo-subtitle">{result ? 'Call report' : 'AI voice assistant'}</span>
          <div className="campaign-demo-timer" aria-label="Call duration">{timer}</div>
          <div className="campaign-demo-controls">
            {phase === 'active' ? <>
              <div className="campaign-demo-action"><button className={`campaign-demo-mute ${muted ? 'is-muted' : ''}`} aria-label={muted ? 'Unmute microphone' : 'Mute microphone'} aria-pressed={muted} onClick={toggleMute}>{muted ? <AudioMutedOutlined /> : <AudioOutlined />}</button><span>{muted ? 'Unmute' : 'Mute'}</span></div>
              <div className="campaign-demo-action"><button className="campaign-demo-hangup" aria-label="End demo call" onClick={end}><PhoneOutlined /></button><span>End call</span></div>
            </> : <div className="campaign-demo-action"><button className="campaign-demo-start" disabled={busy} aria-label={phase === 'finished' ? 'Call again' : 'Start demo call'} onClick={start}>{busy ? <LoadingOutlined spin /> : <PhoneOutlined />}</button><span>{phase === 'connecting' ? 'Connecting…' : phase === 'processing' ? 'Processing…' : phase === 'finished' ? 'Call again' : 'Start call'}</span></div>}
          </div>
        </div>
        {error && <Alert type="error" showIcon title={error} />}
        {turns.length > 0 && !result && <section className="campaign-demo-section">
          <h3>{result ? 'Transcript' : 'Live transcript'}<span>{turns.length} messages</span></h3>
          <div className="campaign-demo-transcript" role="log" aria-label="Call transcript">
            {turns.map((item, i) => <div className="campaign-demo-turn" key={i}><span>{['agent', 'ai', 'model'].includes(String(item.role).toLowerCase()) ? 'AI' : 'You'}</span><p>{item.text}</p></div>)}
          </div>
        </section>}
        {phase === 'finished' && !result && resultUrl && <Button block onClick={() => { setError(''); results(resultUrl, generation.current); }}>Check results again</Button>}
        {result && <div className="campaign-demo-report">
          <div className="campaign-demo-metrics">
            <div><span>Outcome</span><strong>{label(result.call_outcome)}</strong></div>
            <div><span>Appointment</span><strong>{result.appointment_booked ? 'Booked' : 'Not booked'}</strong></div>
          </div>
          <div className="campaign-demo-tabs" role="tablist" aria-label="Call results">
            {[['analysis', 'Analysis', <CheckCircleOutlined key="a" />], ['transcript', 'Transcript', <FileTextOutlined key="t" />], ['recording', 'Recording', <SoundOutlined key="r" />]].map(([key, text, icon]) => <button key={key} id={`demo-tab-${key}`} role="tab" aria-selected={resultTab === key} aria-controls={`demo-panel-${key}`} onClick={() => setResultTab(key)}>{icon}{text}</button>)}
          </div>
          <div role="tabpanel" id={`demo-panel-${resultTab}`} aria-labelledby={`demo-tab-${resultTab}`}>
            {resultTab === 'analysis' && <>
              <section className="campaign-demo-section"><h3>Call summary</h3><p className="campaign-demo-summary">{result.summary || (result.analysis_status === 'failed' ? 'Analysis could not be completed for this call.' : 'No summary available.')}</p></section>
              <div className="campaign-demo-detail-grid">{details.map(([title, text, tone]) => <section className={`campaign-demo-detail ${tone}`} key={title}><h3>{title}</h3><p>{text}</p></section>)}</div>
            </>}
            {resultTab === 'transcript' && turns.length > 0 && <section className="campaign-demo-section">
          <h3>{result ? 'Transcript' : 'Live transcript'}<span>{turns.length} messages</span></h3>
          <div className="campaign-demo-transcript" role="log" aria-label="Call transcript">
            {turns.map((item, i) => <div className="campaign-demo-turn" key={i}><span>{['agent', 'ai', 'model'].includes(String(item.role).toLowerCase()) ? 'AI' : 'You'}</span><p>{item.text}</p></div>)}
          </div>
        </section>}
            {resultTab === 'transcript' && turns.length === 0 && <p className="campaign-demo-empty">No conversation was captured.</p>}
            {resultTab === 'recording' && <section className="campaign-demo-section"><h3>Call recording</h3>{result.recording_available && result.recording_url ? <AuthAudio src={result.recording_url} showLoading /> : <p className="campaign-demo-empty">No recording available.</p>}</section>}
          </div>
        </div>}

      </div>
    </Modal>
  </>;
}
