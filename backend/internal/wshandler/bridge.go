package wshandler

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"go.uber.org/zap"

	"github.com/globussoft/callified-backend/internal/audio"
	"github.com/globussoft/callified-backend/internal/dial"
)

// pcmRMS returns the root-mean-square of a PCM-16 LE buffer (range 0–32767).
func pcmRMS(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		s := int16(binary.LittleEndian.Uint16(pcm[i*2:]))
		sum += float64(s) * float64(s)
	}
	return math.Sqrt(sum / float64(n))
}

// rmsStdDev returns the population standard deviation of vals.
func rmsStdDev(vals []float64) float64 {
	n := len(vals)
	if n == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	mean := sum / float64(n)
	var sqDiff float64
	for _, v := range vals {
		d := v - mean
		sqDiff += d * d
	}
	return math.Sqrt(sqDiff / float64(n))
}

// isLikelySpeech returns true when recent frames are loud AND have enough
// amplitude variation to be speech rather than a ringback tone.
func isLikelySpeech(rmsWindow []float64, minRMS, minStdDev float64) bool {
	if len(rmsWindow) < 10 {
		return false
	}
	// Use the last 10 frames (~200 ms).
	recent := rmsWindow[len(rmsWindow)-10:]
	for _, v := range recent {
		if v < minRMS {
			return false
		}
	}
	return rmsStdDev(recent) > minStdDev
}

// bridgeSendRealtime sends a PCM frame to the bridge channel.
// If the buffer is full it drops the oldest frame and enqueues the new one,
// keeping the relay real-time instead of accumulating stale audio.
func bridgeSendRealtime(ch chan []byte, pcm []byte) {
	select {
	case ch <- pcm:
	default:
		// Buffer full: drain one old frame, then send the latest.
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- pcm:
		default:
		}
	}
}

// hangupBridgeCall tears down the carrier side of a browser-to-phone bridge
// when the agent clicks Hang Up in the browser. It issues a provider-side
// hang-up and closes the Exotel/Twilio media stream so the remote party's
// line is released even if the agent WebSocket disconnects first.
func (h *Handler) hangupBridgeCall(ctx context.Context, callSid string, sess *CallSession) {
	// Agent WebSocket commands use the same immediate Exotel media teardown
	// as the HTTP handler, without waiting for optional REST authorization.
	if h.CloseExotelBridge(callSid) {
		return
	}
	sess.RequestHangup()

	if h.initiator != nil && sess.CampaignID > 0 {
		if err := h.initiator.Hangup(ctx, callSid, sess.CampaignID); err != nil {
			h.log.Warn("bridge: telephony hangup failed",
				zap.String("call_sid", callSid),
				zap.Int64("campaign_id", sess.CampaignID),
				zap.Error(err))
		} else {
			h.log.Info("bridge: telephony hangup sent",
				zap.String("call_sid", callSid))
		}
	}

	if sess.WS != nil {
		_ = sess.WS.Close()
	}
}

// ServeAgent handles /ws/agent?call_sid=XXX for browser-to-phone bridge calls.
//
// The agent's browser connects here to relay audio between their microphone and
// the customer's phone. The Exotel session must already exist (lead's phone is
// ringing or answered) and must have IsBridge=true.
//
// Protocol (JSON over WebSocket):
//
//	Server → Agent: {"type":"status","status":"waiting|connected"}
//	Server → Agent: {"type":"audio","payload":"<base64_pcm16_8k>"}  (phone → browser)
//	Server → Agent: {"type":"hangup"}                               (call ended)
//	Agent  → Server: {"type":"audio","payload":"<base64_pcm16_8k>"} (browser → phone)
func (h *Handler) ServeAgent(w http.ResponseWriter, r *http.Request) {
	callSid := strings.TrimSpace(r.URL.Query().Get("call_sid"))
	if msg := validateMonitorKey(callSid); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	claims, ticketErr := dial.VerifyAgentTicket(h.cfg.JWTSecret, r.URL.Query().Get("ticket"), callSid)
	if ticketErr != nil {
		http.Error(w, "Invalid browser call ticket", http.StatusForbidden)
		return
	}
	if !h.allowOrganizationSocket(w, r, claims.OrgID) {
		return
	}
	if !h.userSessionValid(r.Context(), claims.ActorID, claims.SessionVersion) {
		http.Error(w, "Revoked browser call ticket", http.StatusForbidden)
		return
	}

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.log.Warn("agent ws upgrade failed", zap.Error(err))
		return
	}
	defer conn.Close()
	defer h.watchUserSocket(r.Context(), conn, 0, claims.ActorID, claims.SessionVersion)()

	send := func(v any) {
		b, _ := json.Marshal(v)
		conn.WriteMessage(websocket.TextMessage, b) //nolint:errcheck
	}

	send(map[string]string{"type": "status", "status": "waiting"})

	// Wait up to 60 s for the Exotel session to register (call is ringing).
	sess, ok := h.lookupSession(callSid, 60*time.Second)
	if !ok {
		h.log.Warn("agent: session not found", zap.String("call_sid", callSid))
		send(map[string]string{"type": "error", "msg": "call not found — lead may not have answered yet"})
		return
	}

	// The call index is published before Redis hydration finishes. Waiting on
	// a channel also makes the final identity/codec visible without polling a
	// concurrently written bool.
	readyTimer := time.NewTimer(3 * time.Second)
	defer readyTimer.Stop()
	select {
	case <-sess.bridgeReady:
	case <-readyTimer.C:
		send(map[string]string{"type": "error", "msg": "not a browser-call session"})
		return
	case <-r.Context().Done():
		return
	}

	// FIX (Bug 2 — cross-voice): reject a second connection to the same session.
	// Without this, a browser reconnect or double-click leaves the old goroutine
	// alive and both goroutines write agent audio to the same Exotel WS — the
	// customer hears two voices simultaneously.
	if !sess.agentConnected.CompareAndSwap(false, true) {
		h.log.Warn("agent: duplicate connection rejected", zap.String("call_sid", callSid))
		send(map[string]string{"type": "error", "msg": "another agent tab is already connected to this call"})
		return
	}
	defer sess.agentConnected.Store(false)
	if sess.OrgID != claims.OrgID || sess.UserID != claims.UserID {
		send(map[string]string{"type": "error", "msg": "browser call not found"})
		return
	}

	// FIX (Bug 3 — data race): capture StreamSid and UseUlaw once, right here,
	// after IsBridge is confirmed true. Both fields were set earlier in the same
	// handleStartEvent call that set IsBridge, so they are final by this point.
	// Reading them inside the goroutine on every frame iteration without a
	// happens-before guarantee would be flagged by the race detector.
	streamSid := sess.StreamSid
	useUlaw := sess.UseUlaw
	frameKey := "stream_sid"
	if useUlaw {
		frameKey = "streamSid"
	}

	h.log.Info("agent browser connected — waiting for customer to answer",
		zap.String("call_sid", callSid),
		zap.String("stream_sid", streamSid),
		zap.Bool("use_ulaw", useUlaw),
	)

	agentDone := make(chan struct{})

	// Agent → Exotel: read base64 PCM-16 from agent browser and send to Exotel
	// in paced 20 ms frames. Without pacing, the browser sends small chunks
	// (~11.6 ms at 44.1 kHz) as fast as it produces them; Exotel queues them
	// and plays them back with growing delay, causing the agent's later words
	// to reach the customer many seconds late.
	var customerAudioReady atomic.Bool
	agentPCM := make(chan []byte, 100) // decoded PCM-16 from browser

	// enqueueAgentPCM pushes decoded browser PCM to the send queue.
	// When the queue is full it drops the *oldest* frame, not the newest one,
	// so a short syllable like "is" is not clipped while older silence is discarded.
	enqueueAgentPCM := func(pcm []byte) {
		select {
		case agentPCM <- pcm:
		default:
			select {
			case <-agentPCM: // drop oldest
			default:
			}
			select {
			case agentPCM <- pcm:
			default:
			}
		}
	}

	// Read goroutine: decode browser audio and push to agentPCM.
	go func() {
		defer close(agentDone)
		defer close(agentPCM)
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var data map[string]interface{}
			if json.Unmarshal(msg, &data) != nil {
				continue
			}
			msgType, _ := data["type"].(string)
			// Agent explicitly hung up — tear down the carrier call and stop relaying.
			if msgType == "hangup" {
				h.hangupBridgeCall(r.Context(), callSid, sess)
				return
			}
			// Discard non-audio frames and frames that arrive before "connected".
			if msgType != "audio" || !customerAudioReady.Load() {
				continue
			}
			payload, _ := data["payload"].(string)
			if payload == "" {
				continue
			}
			rawPCM, decErr := base64.StdEncoding.DecodeString(payload)
			if decErr != nil || len(rawPCM) == 0 {
				continue
			}
			enqueueAgentPCM(rawPCM)
		}
	}()

	// Send goroutine: accumulate PCM and emit exactly one 20 ms frame on each
	// 20 ms tick. Tata/Exotel play inbound media in real time; sending queued
	// browser chunks as a burst makes the carrier buffer audio and the customer
	// hears the agent several seconds late.
	const pcmFrameSize = 320
	go func() {
		var buf []byte
		appendPCM := func(pcm []byte) {
			buf = append(buf, pcm...)
			// Keep only the latest ~200 ms if the browser/network bursts.
			if len(buf) > pcmFrameSize*10 {
				buf = buf[len(buf)-pcmFrameSize*10:]
			}
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()

		for {
			if len(buf) < pcmFrameSize {
				select {
				case pcm, ok := <-agentPCM:
					if !ok {
						return
					}
					appendPCM(pcm)
					continue
				case <-agentDone:
					return
				}
			}

			select {
			case pcm, ok := <-agentPCM:
				if !ok {
					return
				}
				appendPCM(pcm)
			case <-ticker.C:
				framePCM := buf[:pcmFrameSize]
				buf = buf[pcmFrameSize:]
				// Record agent audio for the server-side stereo WAV.
				sess.AppendTTSChunk(framePCM)
				// Convert PCM-16 → μ-law when the Exotel session uses μ-law encoding.
				// (Voicebot applet uses PCM-16 directly; Passthru/Twilio uses μ-law.)
				var audioBytes []byte
				if useUlaw {
					audioBytes = audio.PCMToUlaw(framePCM)
				} else {
					audioBytes = framePCM
				}
				if !sess.HangupRequested() {
					frameData := map[string]interface{}{
						"event":  "media",
						frameKey: streamSid,
						"media":  map[string]string{"payload": base64.StdEncoding.EncodeToString(audioBytes)},
					}
					if sess.Provider == "tata" {
						frameData["streamSid"] = streamSid
						frameData["stream_sid"] = streamSid
						frameData["sequenceNumber"] = sess.outboundSeq.Add(1)
					}
					if sess.Provider == "plivo" {
						frameData = plivoAudioFrame(audioBytes)
					}
					frame, _ := json.Marshal(frameData)
					sess.SendText(frame) //nolint:errcheck
				}
			case <-agentDone:
				return
			}
		}
	}()

	// ── Wait for customer to answer, then relay audio ───────────────────────
	//
	// "connected" is sent to the browser only after we're confident the customer
	// has actually answered. The browser's connectedRef guard means it won't send
	// any mic audio until it receives "connected" — so delaying "connected" prevents
	// browser audio from accumulating in Exotel's buffer during ringing.
	//
	// Three signals can open the gate (first one wins):
	//  1. Customer speech detected in BridgeCh (loud + variable amplitude) — primary
	//  2. Exotel "in-progress" webhook via Redis — secondary
	//  3. 30s absolute fallback (customer silent throughout or webhook not configured)
	//
	// Ringback tones/music can be loud and sustained, so we also require:
	//    - at least 4s have passed since the first Exotel media frame (the phone
	//      needs time to ring before a human can answer), and
	//    - the recent frames have high amplitude variation (speech modulates;
	//      a pure ringback tone is steady).

	// Redis webhook signal (fires if Exotel status webhook arrives)
	answeredCh := make(chan struct{}, 1)
	go func() {
		if h.store.WaitBridgeAnswered(r.Context(), callSid, 30*time.Second) {
			select {
			case answeredCh <- struct{}{}:
			default:
			}
		}
	}()

	fallback := time.NewTimer(30 * time.Second)
	defer fallback.Stop()
	connectedSent := false
	var firstMediaTime time.Time
	rmsWindow := make([]float64, 0, 50) // rolling RMS history

	// Exotel/Tata → Agent relay loop. Also detects customer speech to trigger
	// "connected" for legacy Exotel streams.
	for {
		select {
		case pcm, chOk := <-sess.BridgeCh:
			if !chOk {
				send(map[string]string{"type": "hangup"})
				return
			}
			if (sess.Provider == "plivo" || sess.Provider == "tata" || (sess.Provider == "exotel" && !useUlaw)) && !connectedSent {
				connectedSent = true
				customerAudioReady.Store(true)
				fallback.Stop()
				h.log.Info("bridge: media started — sending connected",
					zap.String("call_sid", callSid),
					zap.String("provider", sess.Provider),
					zap.Bool("use_ulaw", useUlaw))
				send(map[string]string{"type": "status", "status": "connected"})
			}
			// Always forward customer audio so agent can hear ringing/speech.
			outMsg, _ := json.Marshal(map[string]string{
				"type":    "audio",
				"payload": base64.StdEncoding.EncodeToString(pcm),
			})
			if err := conn.WriteMessage(websocket.TextMessage, outMsg); err != nil {
				return
			}
			// Customer speech detected → open agent mic gate immediately.
			// During ringing Exotel sends near-silence (RMS < 50); real speech
			// from an answered customer is reliably above 500. We also wait at
			// least 4s after the first media frame and require amplitude variance
			// to avoid opening the gate on a ringback tone or music.
			if !connectedSent {
				if firstMediaTime.IsZero() {
					firstMediaTime = time.Now()
				}
				rms := pcmRMS(pcm)
				rmsWindow = append(rmsWindow, rms)
				if len(rmsWindow) > 50 {
					rmsWindow = rmsWindow[len(rmsWindow)-50:]
				}
				if time.Since(firstMediaTime) >= 4*time.Second && isLikelySpeech(rmsWindow, 500, 100) {
					connectedSent = true
					customerAudioReady.Store(true)
					fallback.Stop()
					h.log.Info("bridge: customer speech detected — sending connected",
						zap.String("call_sid", callSid),
						zap.Float64("rms_stddev", rmsStdDev(rmsWindow[len(rmsWindow)-10:])))
					send(map[string]string{"type": "status", "status": "connected"})
				}
			}

		case <-answeredCh:
			if !connectedSent {
				connectedSent = true
				customerAudioReady.Store(true)
				fallback.Stop()
				h.log.Info("bridge: webhook signal — sending connected",
					zap.String("call_sid", callSid))
				send(map[string]string{"type": "status", "status": "connected"})
			}

		case <-fallback.C:
			if !connectedSent {
				connectedSent = true
				customerAudioReady.Store(true)
				h.log.Info("bridge: 30s fallback — sending connected",
					zap.String("call_sid", callSid))
				send(map[string]string{"type": "status", "status": "connected"})
			}

		case <-agentDone:
			return
		}
	}
}
