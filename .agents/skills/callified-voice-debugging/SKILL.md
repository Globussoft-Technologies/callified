---
name: callified-voice-debugging
description: Diagnose Callified voice issues such as delayed greetings, missing audio, hangups, and mismatched call statuses across Exotel, Tata Tele, Plivo, and Gemini Live. Use for call-path troubleshooting, not provider pricing or procurement.
---

# Callified Voice Debugging

1. Establish the environment, provider, call direction, AI or browser mode, campaign, and a redacted call ID or time window. Consult the applicable provider section of [Voice testing](../../../docs/VOICE_TESTING.md). Do not infer the provider or production health from a single UI badge.
2. Follow the same call from `backend/internal/dial/` through provider callbacks in `backend/internal/api/` and media handling in `backend/internal/wshandler/`. For Gemini Live, continue into `backend/internal/realtime/`; for finalization and charging, see `backend/internal/recording/` and `backend/internal/db/credits.go`. Map carrier call IDs, internal call IDs, and stream IDs using server-side context; they are not interchangeable.
3. Build a timeline: dial accepted, carrier answer, media attached, AI ready, first generated audio, first audio sent to the carrier, and final outcome. Distinguish carrier answer from audible greeting, model text from audio, and the inbound caller's result from the forwarded recipient's result. Mark missing evidence rather than guessing.
4. Inspect the first boundary where timing or state diverges. Check negotiated codec and sample rate, conversion, pacing, and interruption when audio is implicated. Preserve provider verification and tenant scoping. Retries, reconnects, and duplicate callbacks must not create duplicate billable calls.
5. Prefer focused Go tests and simulated callbacks or media over real calls. Do not dial, change number routing, restart services, or deploy without a specific request. Use authorized read-only diagnostics, redact numbers and secrets, and report whether end-to-end carrier audio was verified.
