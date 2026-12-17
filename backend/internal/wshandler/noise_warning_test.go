package wshandler

import (
	"encoding/base64"
	"encoding/binary"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func noiseTestFrame(amplitude int16) []byte {
	p := make([]byte, 320)
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 160; i++ {
		v := amplitude
		if r.Intn(2) == 0 {
			v = -v
		}
		binary.LittleEndian.PutUint16(p[i*2:], uint16(v))
	}
	return p
}
func TestNoiseWarningRequiresSustainedNoiseAndPreservesPCM(t *testing.T) {
	start := time.Now()
	pcm := noiseTestFrame(1200)
	original := append([]byte(nil), pcm...)
	var n noiseWarning
	for i := 0; i < 250; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.False(t, n.pending, "five seconds must not trigger")
	for i := 250; i < 300; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.True(t, n.pending)
	require.Equal(t, original, pcm)
}
func TestNoiseWarningIgnoresQuietSpeechImpulsesAndPlayback(t *testing.T) {
	for _, mode := range []string{"silence", "low_noise", "speech", "impulse", "playback"} {
		t.Run(mode, func(t *testing.T) {
			var n noiseWarning
			start := time.Now()
			for i := 0; i < 500; i++ {
				p := noiseTestFrame(1200)
				switch mode {
				case "silence":
					p = noiseTestFrame(0)
				case "low_noise":
					p = noiseTestFrame(100)
				case "speech":
					for j := 0; j < 160; j++ {
						v := int16(2500 * math.Sin(2*math.Pi*200*float64(j)/8000))
						binary.LittleEndian.PutUint16(p[j*2:], uint16(v))
					}
				case "impulse":
					if i%50 != 0 {
						p = noiseTestFrame(0)
					}
				}
				n.observe(p, start.Add(time.Duration(i)*20*time.Millisecond), mode == "playback")
			}
			require.False(t, n.pending)
		})
	}
}
func TestNoiseWarningDeliversOnlyOnceAndRetriesUnavailableResponder(t *testing.T) {
	s := NewCallSession("web_sim_noise", nil, zap.NewNop())
	s.GeminiLive = true
	s.greetingSent.Store(true)
	// Seed a sustained-noise finding rather than sleeping through audio.
	s.noiseWarning = noiseWarning{pending: true, quietFor: 6 * time.Second, expires: time.Now().Add(time.Minute)}
	s.observeNoiseWarning(noiseTestFrame(1200))
	require.False(t, s.noiseWarning.sent)
	calls := 0
	s.SetLiveResponder(func(message string) bool { calls++; require.Equal(t, noiseWarningInstruction, message); return true })
	s.observeNoiseWarning(noiseTestFrame(1200))
	s.observeNoiseWarning(noiseTestFrame(1200))
	require.Equal(t, 1, calls)
	require.True(t, s.noiseWarning.sent)
	require.False(t, s.IsBargeInActive())
}
func TestNoiseWarningDefersDuringSpeechClosingAndBridge(t *testing.T) {
	for _, mode := range []string{"customer", "ai", "closing", "bridge", "playback", "pending_reply"} {
		t.Run(mode, func(t *testing.T) {
			s := NewCallSession("web_sim_noise", nil, zap.NewNop())
			s.GeminiLive = true
			s.greetingSent.Store(true)
			s.noiseWarning = noiseWarning{pending: true, quietFor: 6 * time.Second, expires: time.Now().Add(time.Minute)}
			calls := 0
			s.SetLiveResponder(func(string) bool { calls++; return true })
			switch mode {
			case "customer":
				s.noiseSpeechNano.Store(time.Now().UnixNano())
			case "ai":
				s.SetTTSPlaying(true)
			case "closing":
				s.RequestFinalClose()
			case "bridge":
				s.IsBridge = true
			case "playback":
				s.MarkAudioSent()
			case "pending_reply":
				s.noiseReplyPending.Store(true)
			}
			s.observeNoiseWarning(noiseTestFrame(1200))
			require.Zero(t, calls)
		})
	}
}
func TestNoiseWarningResetsAfterAudioGap(t *testing.T) {
	var n noiseWarning
	now := time.Now()
	for i := 0; i < 200; i++ {
		n.observe(noiseTestFrame(1200), now.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	n.observe(noiseTestFrame(1200), now.Add(10*time.Second), false)
	require.Zero(t, n.noisyFor)
	require.False(t, n.pending)
}

func TestNoiseWarningCarrierPathsPreserveCustomerAudio(t *testing.T) {
	for _, jsonMedia := range []bool{false, true} {
		name := "binary"
		if jsonMedia {
			name = "json_media"
		}
		t.Run(name, func(t *testing.T) {
			s := NewCallSession("web_sim_noise", nil, zap.NewNop())
			s.GeminiLive = true
			s.UseUlaw = false
			s.greetingSent.Store(true)
			s.noiseWarning = noiseWarning{pending: true, quietFor: 6 * time.Second, expires: time.Now().Add(time.Minute)}
			calls := 0
			s.SetLiveResponder(func(string) bool { calls++; return true })
			pcm := noiseTestFrame(1200)
			h := &Handler{}
			if jsonMedia {
				h.handleMediaEvent(s, map[string]interface{}{"media": map[string]interface{}{"payload": base64.StdEncoding.EncodeToString(pcm)}})
			} else {
				h.handleBinaryFrame(s, pcm)
			}
			require.Equal(t, 1, calls)
			select {
			case queued := <-s.AudioIn:
				require.Equal(t, pcm, queued)
			default:
				t.Fatal("customer audio was not forwarded")
			}
			require.False(t, s.IsBargeInActive())
		})
	}
}

// Band-limited random noise resembles a telephone channel, unlike the old
// alternating-sign fixture. Its zero crossings overlap the speech range.
func bandLimitedNoiseFrames(count int) [][]byte {
	r := rand.New(rand.NewSource(42))
	previous := 0.0
	frames := make([][]byte, count)
	for i := range frames {
		p := make([]byte, 320)
		for j := 0; j < 160; j++ {
			previous = 0.8*previous + 0.2*r.NormFloat64()*3600
			binary.LittleEndian.PutUint16(p[j*2:], uint16(int16(previous)))
		}
		frames[i] = p
	}
	return frames
}
func TestNoiseWarningDetectsTelephoneBandLimitedNoise(t *testing.T) {
	var n noiseWarning
	start := time.Now()
	for i, p := range bandLimitedNoiseFrames(400) {
		n.observe(p, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.True(t, n.pending, "steady telephone-band noise should not be rejected as speech solely by its zero crossings")
}
func TestNoiseWarningKeepsFindingAcrossConversation(t *testing.T) {
	var n noiseWarning
	start := time.Now()
	p := noiseTestFrame(1200)
	for i := 0; i < 300; i++ {
		n.observe(p, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.True(t, n.pending)
	n.observe(p, start.Add(6*time.Second), true)
	require.True(t, n.pending, "a reply should defer a warning without erasing a recent finding")
	require.Zero(t, n.quietFor)
}

func TestNoiseWarningAccumulatesAcrossAIPauses(t *testing.T) {
	var n noiseWarning
	start := time.Now()
	pcm := noiseTestFrame(1200)
	for i := 0; i < 150; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.False(t, n.pending)
	for i := 150; i < 250; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), true)
	}
	for i := 250; i < 400; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.True(t, n.pending, "normal AI turns must not require six new seconds of noise")
}
func TestNoiseWarningNormalLogsWithoutDiagnosticCapture(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	s := NewCallSession("web_sim_noise", nil, zap.New(core))
	s.GeminiLive = true
	s.greetingSent.Store(true)
	s.SetLiveResponder(func(string) bool { return true })
	start := time.Now()
	for i, p := range bandLimitedNoiseFrames(400) {
		s.observeNoiseWarningAt(p, start.Add(time.Duration(i)*20*time.Millisecond))
	}
	require.True(t, s.noiseWarning.sent)
	require.Equal(t, 1, logs.FilterMessage("noise warning: sustained noise detected").Len())
	require.Equal(t, 1, logs.FilterMessage("noise warning: notice requested").Len())
	s.markNoiseNoticeAudio()
	s.finishNoiseNotice(true)
	require.Equal(t, 1, logs.FilterMessage("noise warning: response audio received").Len())
	require.True(t, logs.FilterMessage("noise warning: response ended").All()[0].ContextMap()["interrupted"].(bool))
	require.False(t, s.noiseNoticeQueued.Load())
	require.False(t, s.noiseNoticePlaying.Load())
}
func TestNoiseWarningDoesNotAssociateLaterResponseWithEmptyNotice(t *testing.T) {
	s := NewCallSession("web_sim_noise", nil, zap.NewNop())
	s.noiseNoticeQueued.Store(true)
	s.finishNoiseNotice(false)
	s.markNoiseNoticeAudio()
	require.False(t, s.noiseNoticePlaying.Load())
}

func TestNoiseWarningExpiresPartialEvidenceDuringLongReply(t *testing.T) {
	var n noiseWarning
	start := time.Now()
	pcm := noiseTestFrame(1200)
	for i := 0; i < 150; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	for i := 150; i < 1100; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), true)
	}
	require.Zero(t, n.noisyFor)
	for i := 1100; i < 1250; i++ {
		n.observe(pcm, start.Add(time.Duration(i)*20*time.Millisecond), false)
	}
	require.False(t, n.pending)
}
