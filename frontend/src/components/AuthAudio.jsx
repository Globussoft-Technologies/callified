import React, { useEffect, useState } from 'react';
import { LoadingOutlined } from '@ant-design/icons';
import { useAuth } from '../contexts/AuthContext';
const audioStyles = `
.auth-audio { width: 100%; }
.auth-audio audio[hidden] { display: none !important; }
.auth-audio-placeholder { min-height: 48px; display: flex; align-items: center; justify-content: center; flex-wrap: wrap; gap: 10px; padding: 10px 14px; box-sizing: border-box; border-radius: 12px; background: var(--surface-muted); border: 1px solid var(--border); color: var(--text-secondary); font-family: inherit; font-size: 12px; }
.auth-audio-placeholder .anticon { font-size: 17px; color: #8183f5; }
.auth-audio-error { justify-content: space-between; }
.auth-audio-error button { border: 1px solid var(--border); border-radius: 6px; background: var(--surface); color: #8183f5; padding: 5px 10px; font-family: inherit; font-weight: 600; cursor: pointer; }
.auth-audio-error button:focus-visible { outline: 2px solid #8183f5; outline-offset: 2px; }
`;

// Protected recordings are fetched with the auth header; tokens never enter URLs.
// Key by source so switching recordings cannot show the previous call's audio.
export default function AuthAudio({ src, ...props }) {
  return <AuthAudioSource key={src || 'empty'} src={src} {...props} />;
}

function AuthAudioSource({ src, showLoading = false, onCanPlay, onLoadedMetadata, onError, ...props }) {
  const { apiFetch } = useAuth();
  const [audioSrc, setAudioSrc] = useState(null);
  const [status, setStatus] = useState(src ? 'loading' : 'empty');
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    if (!src) return;
    let cancelled = false;
    let createdUrl = null;
    const controller = new AbortController();
    // Reset when retrying or auth changes while this recording is mounted.
    // eslint-disable-next-line react-hooks/set-state-in-effect
    setStatus('loading');
    setAudioSrc(null);
    if (!src.startsWith('/api/recordings/')) {
      setAudioSrc(src);
    } else {
      apiFetch(src, { signal: controller.signal })
        .then(response => response.ok ? response.blob() : Promise.reject(new Error('Recording download failed')))
        .then(blob => {
          if (cancelled) return;
          createdUrl = URL.createObjectURL(blob);
          setAudioSrc(createdUrl);
        })
        .catch(() => { if (!cancelled) setStatus('error'); });
    }
    return () => {
      cancelled = true;
      controller.abort();
      if (createdUrl) URL.revokeObjectURL(createdUrl);
    };
  }, [src, apiFetch, attempt]);

  // Remount on retry even when React batches resetting the same external URL.
  // A new media element forces the browser to run resource selection again.
  const player = <audio key={attempt}
    controls {...props} src={audioSrc || undefined}
    preload={props.preload ?? (showLoading ? 'auto' : undefined)}
    hidden={showLoading && status !== 'ready'}
    onLoadedMetadata={event => { onLoadedMetadata?.(event); }}
    onCanPlay={event => { setStatus('ready'); onCanPlay?.(event); }}
    onError={event => { if (audioSrc) setStatus('error'); onError?.(event); }}
  />;
  if (!showLoading) return player;
  return <div className="auth-audio" aria-busy={status === 'loading'}>
    <style>{audioStyles}</style>
    {status === 'loading' && <div className="auth-audio-placeholder" role="status" aria-live="polite"><LoadingOutlined spin aria-hidden="true" /><span>Loading recording…</span></div>}
    {status === 'error' && <div className="auth-audio-placeholder auth-audio-error" role="alert"><span>Couldn’t load the recording.</span><button type="button" onClick={() => setAttempt(value => value + 1)}>Retry</button></div>}
    {status === 'empty' && <div className="auth-audio-placeholder">No recording available.</div>}
    {player}
  </div>;
}
