package wshandler

import (
	"encoding/binary"
	"math"
	"sort"
	"time"

	"go.uber.org/zap"
)

// noiseWarning is owned by the carrier reader. Transcription activity is stored
// separately as an atomic because Gemini callbacks run on another goroutine.
// This conservative, advisory detector never changes audio or triggers barge-in.
// Stable noise can be estimated; overlapping speakers cannot be identified here.
type noiseWarning struct {
	remainder      []byte
	levels         []float64
	voiced         int
	noisyFor       time.Duration
	quietFor       time.Duration
	pending        bool
	sent           bool
	lastFrame      time.Time
	expires        time.Time
	started        bool
	detectedLogged bool
	lastReport     time.Time
	floor          float64
	peakRatio      float64
	voicedFraction float64
	evidenceAt     time.Time
}

const noiseWarningInstruction = `SYSTEM BACKGROUND-NOISE NOTICE: Sustained background noise was detected. At this natural pause, say just once in CURRENT_REPLY_LANGUAGE: "There seems to be some background noise. Could you move somewhere quieter?" Do not say the customer was not understood, discard their answers, repeat a call-flow question, book anything, or end the call. Wait for the customer afterwards and continue from the existing conversation. If the customer starts speaking, listen and address them first; do not repeat this notice.`

// observe processes fixed 20ms frames of unmodified 8kHz PCM. A low percentile
// estimates the floor; modulation and peaks conservatively defer to speech.
func (n *noiseWarning) observe(pcm []byte, now time.Time, blocked bool) {
	if n.sent {
		return
	}
	if n.noisyFor > 0 && !n.evidenceAt.IsZero() && now.Sub(n.evidenceAt) > 15*time.Second {
		n.noisyFor = 0
		n.pending = false
	}
	gap := !n.lastFrame.IsZero() && now.Sub(n.lastFrame) > time.Second
	if gap || blocked {
		n.remainder = nil
		n.levels = nil
		n.voiced = 0
		n.quietFor = 0
		if gap {
			n.noisyFor = 0
			n.pending = false
		}
	}
	n.lastFrame = now
	if n.pending && now.After(n.expires) {
		n.pending = false
		n.noisyFor = 0
	}
	if blocked {
		return
	}
	n.remainder = append(n.remainder, pcm...)
	for len(n.remainder) >= 320 {
		frame := n.remainder[:320]
		n.remainder = n.remainder[320:]
		rms, voiced := noiseFrameFeatures(frame)
		if voiced {
			n.voiced++
			n.quietFor = 0
		} else {
			n.quietFor += 20 * time.Millisecond
		}
		// A sudden energy rise can be an unvoiced word even without periodicity.
		if n.floor > 0 && rms > n.floor*2 {
			n.quietFor = 0
		}
		n.levels = append(n.levels, rms)
		if len(n.levels) < 50 {
			continue
		}
		sorted := append([]float64(nil), n.levels...)
		sort.Float64s(sorted)
		n.floor = sorted[5]
		n.peakRatio = sorted[45] / math.Max(n.floor, 1)
		n.voicedFraction = float64(n.voiced) / 50
		stable := n.floor >= 700 && n.peakRatio <= 2 && n.voicedFraction <= 0.1
		if stable {
			n.evidenceAt = now
			n.noisyFor += time.Second
			if n.noisyFor >= 6*time.Second {
				n.pending = true
				n.expires = now.Add(15 * time.Second)
			}
		} else if n.noisyFor > 0 {
			n.noisyFor -= time.Second
		}
		// Normal turn-taking postpones delivery; it does not erase recent evidence.
		n.levels = nil
		n.voiced = 0
	}
}

// Periodicity helps distinguish voiced speech from band-limited broadband
// noise. Zero crossings alone classify fan/telephone noise as speech. This is
// still an advisory heuristic, not a speaker separator or speech recognizer.
func noiseFrameFeatures(frame []byte) (float64, bool) {
	var values [160]float64
	mean := 0.0
	for i := range values {
		values[i] = float64(int16(binary.LittleEndian.Uint16(frame[2*i:])))
		mean += values[i]
	}
	mean /= 160
	energy := 0.0
	for i := range values {
		values[i] -= mean
		energy += values[i] * values[i]
	}
	rms := math.Sqrt(energy / 160)
	if rms < 250 {
		return rms, false
	}
	for lag := 16; lag <= 100; lag += 2 {
		cross, left, right := 0.0, 0.0, 0.0
		for i := lag; i < len(values); i++ {
			a, b := values[i], values[i-lag]
			cross += a * b
			left += a * a
			right += b * b
		}
		if left > 0 && right > 0 && cross/math.Sqrt(left*right) > 0.7 {
			return rms, true
		}
	}
	return rms, false
}

func (s *CallSession) observeNoiseWarning(pcm []byte) { s.observeNoiseWarningAt(pcm, time.Now()) }

func (s *CallSession) observeNoiseWarningAt(pcm []byte, now time.Time) {
	if s.IsBridge || !s.GeminiLive {
		return
	}
	n := &s.noiseWarning
	if n.sent {
		return
	}
	if !n.started {
		n.started = true
		s.Log.Info("noise warning: monitor active", zap.String("call_sid", s.CallSid))
	}
	// Do not measure AI playback or its carrier echo as customer noise. Customer
	// speech/pending replies block delivery separately, without restarting the
	// entire measurement every time either side takes a turn.
	aiBusy := s.IsTTSPlaying() || now.Sub(time.Unix(0, s.lastAudioSentNano.Load())) < 1500*time.Millisecond
	n.observe(pcm, now, aiBusy)
	if n.pending && !n.detectedLogged {
		n.detectedLogged = true
		s.Log.Info("noise warning: sustained noise detected", zap.String("call_sid", s.CallSid), zap.Float64("noise_rms", n.floor), zap.Duration("noise_duration", n.noisyFor))
	}
	blocked := aiBusy || s.noiseReplyPending.Load() || s.IsFinalClosing() || s.HangupRequested() || now.Sub(time.Unix(0, s.noiseSpeechNano.Load())) < 2*time.Second
	if n.lastReport.IsZero() || now.Sub(n.lastReport) >= 15*time.Second {
		n.lastReport = now
		s.Log.Info("noise warning: monitor status", zap.String("call_sid", s.CallSid), zap.Float64("noise_rms", n.floor), zap.Float64("peak_to_floor", n.peakRatio), zap.Float64("voiced_fraction", n.voicedFraction), zap.Bool("pending", n.pending), zap.Bool("delivery_blocked", blocked))
	}
	if blocked || !n.pending || n.quietFor < time.Second || !s.greetingSent.Load() {
		return
	}
	if s.PlaybackTracker != nil && s.PlaybackTracker.RemainingDuration() > 500*time.Millisecond {
		return
	}
	// Request acceptance means queued, not heard. Audio/turn callbacks log the
	// subsequent response separately, without claiming acoustic delivery.
	s.noiseNoticeQueued.Store(true)
	if s.RequestLiveResponse(noiseWarningInstruction) {
		n.sent = true
		s.Log.Info("noise warning: notice requested", zap.String("call_sid", s.CallSid))
		s.InputDiagnostic.Event("background_noise_warning", "once-per-call notice requested at idle pause")
	} else {
		s.noiseNoticeQueued.Store(false)
	}
}

func (s *CallSession) markNoiseNoticeAudio() {
	if s.noiseNoticeQueued.CompareAndSwap(true, false) {
		s.noiseNoticePlaying.Store(true)
		s.Log.Info("noise warning: response audio received", zap.String("call_sid", s.CallSid))
	}
}

func (s *CallSession) finishNoiseNotice(interrupted bool) {
	queued := s.noiseNoticeQueued.Swap(false)
	playing := s.noiseNoticePlaying.Swap(false)
	if queued || playing {
		s.Log.Info("noise warning: response ended", zap.String("call_sid", s.CallSid), zap.Bool("audio_received", playing), zap.Bool("interrupted", interrupted))
	}
}
