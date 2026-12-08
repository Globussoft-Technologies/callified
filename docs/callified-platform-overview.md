# Callified — Platform Overview

Callified is an AI-powered calling and CRM platform. It helps businesses contact leads, hold conversations, capture customer requirements, and manage follow-ups from one place.

This document describes the repository's capabilities and the latest verified test-server status as of **27 November 2026**. Feature availability depends on deployment configuration and connected provider accounts. Intended AI behavior is not a guarantee of every response.

## 1. Product setup

Create a product and provide the information the agent should use:

- **Website URL:** Researches supported website pages and creates AI notes.
- **Manual notes:** Adds approved product details, pricing, policies, FAQs, or reference material.
- **Call-flow instructions:** Defines the call's purpose, important questions, restrictions, and closing behavior.
- **Agent settings:** Configures the representative's name, language, and voice.

Website research can miss information. Review the extracted notes before using them in customer calls.

## 2. Product controls

| Setting | Checked | Unchecked |
| --- | --- | --- |
| **Use manual notes** | Uses manual notes together with available website AI notes. | Excludes manual notes; website AI notes remain available. |
| **Allow follow-ups based on customer answers** | Can ask relevant new questions grounded in the conversation and product information. | Stays within the configured call-flow questions, with clarification when needed. |

Explicit restrictions such as **“ask only these questions”** still limit additional questions. Save product changes before starting a new call.

## 3. Leads and campaigns

Add or import customer details, select the product, configure the campaign, and assign the appropriate team members.

A campaign brings together:

- Who to contact.
- Which product to discuss.
- What the agent should achieve.
- Which language and voice to use.
- When calls should run.

## 4. Calling modes

| Mode | Behavior |
| --- | --- |
| **AI campaign call** | The AI calls a lead and follows the configured objective. |
| **Manual AI call** | A user initiates an AI call from the dashboard. |
| **Browser-to-phone call** | A human agent speaks with the customer through the browser. |
| **Web simulation** | Tests the AI conversation through the browser. |

Browser-to-phone calls bypass Gemini, STT, and TTS. They depend on the telephony provider, browser microphone, and audio connection. The Tata browser-call fix preserves bridge mode and initializes the browser bridge without starting the AI pipeline.

## 5. Natural conversation

The call flow guides the conversation rather than acting as a rigid question list.

The agent is instructed to:

- Answer customer questions using available product knowledge.
- Handle interruptions and listen to the customer.
- Remember answers already given during the conversation.
- Accept information provided out of order.
- Avoid automatically repeating the previous question after answering a side question.
- Ask relevant follow-ups when enabled.
- Respect refusal, postponement, and requests to stop.
- Avoid forcing an appointment when the call's objective does not require one.
- Address outstanding customer questions before a normal closing.
- Answer direct questions about being AI honestly and briefly.

These are intended behaviors. Recognition quality and model responses still require real-call validation. Remembering answers within a call is distinct from retrieving context from previous calls; cross-call memory is not validated by this overview.

### Example

**Call-flow question:** “What type of windows do you need?”

**Customer:** “I need bedroom windows. My house is beside a busy road.”

With follow-ups enabled and sound-insulating glass mentioned in the notes, the agent may ask:

> “Is reducing traffic noise one of your main priorities?”

If the customer asks about price, the agent should answer from available information, then continue with a useful unanswered topic. It should not invent a price or automatically repeat the previous question.

## 6. Speech and audio processing

In a Gemini Live call, Gemini handles incoming customer audio, generates spoken responses, and supplies customer and agent transcription events.

The incoming audio path can include:

**Customer audio → decoding and echo handling → optional Hush → optional volume adjustment → Gemini Live**

- **Hush** attempts to reduce background noise in incoming customer audio.
- **Volume adjustment** can raise quiet audio within limits.
- These stages do not guarantee perfect recognition.
- Quiet words, overlapping voices, distortion, and poor telephone audio can still cause problems.
- Two equally loud, overlapping voices are difficult to separate; suppression may preserve the wrong speaker or damage customer speech.
- Hush failures are designed to fall back to original audio.

The separate legacy calling pipeline supports Sarvam or Deepgram for speech recognition, an LLM for responses, and a TTS provider for speech.

### APIs and models

| Purpose | API / model |
| --- | --- |
| Live AI call audio and transcription | Gemini Live; configured code default `gemini-3.8-live` when no override is set. |
| Testgo1 text generation and relevant post-call processing | Gemini API, `gemini-3.5-flash-lite` after the latest update. |
| Testgo2 text generation and relevant post-call processing | Gemini API, `gemini-3.5-flash-lite` at the last check. |
| Legacy speech recognition | Sarvam `saaras:v3-realtime` or Deepgram `nova-2`, according to language and configuration. |

Gemini Live calls do not use the separate Sarvam or Deepgram transcription path. A successful text-generation request does not establish that the Live model or a complete phone call works.

## 7. Background-noise warning

The new feature deployed to testgo1 monitors incoming audio before Hush and volume adjustment.

For Gemini Live calls, it:

- Looks for approximately six seconds of sustained steady noise using conservative audio heuristics.
- Defers during detected customer speech, AI playback, pending replies, and closing.
- Requests a polite warning at an idle pause, in the call's current reply language.
- Limits the notice to one request per call.
- Preserves customer audio and normal interruption handling.
- Skips human browser bridge calls.

Example notice:

> “There seems to be some background noise. Could you move somewhere quieter?”

Silence, low volume, an unclear transcript, or a brief sound alone should not trigger the notice. Detection is an estimate: it may miss some noise and cannot reliably separate overlapping speakers. Real-call testing is pending. The once-per-call flag records an accepted warning request, not proof that the customer heard the complete notice.

## 8. Call results and transcript review

After a call, Callified can save:

- Customer and agent transcript turns.
- The call recording.
- Call duration and status.
- A conversation summary and analysis.
- Customer requirements and lead updates.
- Appointment or follow-up details when applicable.

For supported Gemini Live recordings, an additional audio review can suggest transcript corrections. The live transcript is persisted first; review suggestions retain the original text for auditing.

Post-call review does not change what the AI heard or how it responded during the live conversation.

## 9. Recording storage

The code supports deployment-based recording storage selection:

| Deployment | Recording storage |
| --- | --- |
| Hostname starting with `test`, such as `testgo1.callified.ai` | SFTP/NAS when configured. |
| Non-test deployment, such as `app.callified.ai` | Oracle Object Storage when configured; S3 is also supported. |

Selection uses the backend's configured `PUBLIC_SERVER_URL` at startup, not an arbitrary browser request URL. The current test rule checks whether the hostname **starts with** `test`, rather than containing `test` anywhere.

Relevant failure paths support local recording fallback. This routing applies to recordings; it does not imply that all uploaded documents or other files use the same storage.

### Pending testgo2 configuration

The last inspection found testgo2 using the older SFTP address and port, with upload failures:

| Setting | Last observed | Requested replacement |
| --- | --- | --- |
| Host | `125.16.67.187` | `103.97.246.4` |
| Port | `22` | `8905` |
| Username | `callified-dev-media` | Same |
| Base path | `/callified-dev-media` | Same |

The replacement connection settings have not been applied as part of the work summarized here. Credentials must remain outside this document and version control.

## 10. Team and business workflows

The platform includes:

- Role-based access for admins, team leaders, agents, and viewers.
- Campaign and lead management.
- Call monitoring and agent assistance.
- WhatsApp and email integrations.
- Follow-up scheduling.
- Reporting and exports.
- Billing and credit management.
- APIs and webhooks for external integrations.

Availability depends on deployment configuration, permissions, and connected provider accounts.

## 11. Technology stack

| Layer | Technology |
| --- | --- |
| Backend | Go, HTTP APIs, WebSockets |
| Dashboard | React and Vite |
| Primary database | MySQL |
| Call state and sessions | Redis |
| Document knowledge retrieval | Separate Python RAG service using FAISS and sentence-transformers |
| AI voice conversations | Gemini Live |
| Other speech integrations | Sarvam, Deepgram, and configured TTS providers |
| Recording storage | SFTP/NAS, Oracle Object Storage, or S3 according to configuration |
| Telephony | Provider integrations including Tata, Exotel, Twilio, and Plivo |

## 12. Latest verified test-server status

Status as of **27 November 2026**:

| Item | Verified status |
| --- | --- |
| Testgo1 Gemini text model | Updated to `gemini-3.5-flash-lite`; generation returned HTTP 200. |
| Testgo1 API key | Copied from testgo2 into general Gemini and Gemini Live settings; loaded after restart. |
| Testgo1 model compatibility | Backend updated to omit unsupported `thinkingBudget: 0` for the newer text model. |
| Testgo1 background-noise warning | Deployed; automated checks passed; real-call validation pending. |
| Testgo1 backend and database | Health checks passed after the latest deployment. |
| Testgo2 text generation | Successfully tested with `gemini-3.5-flash-lite`. |
| Gemini Live calls after the key change | Still require a real-call test. |
| Testgo2 during the latest testgo1 changes | Not modified or restarted. |

Both servers now use the same Gemini key, so they share the associated Google project's quotas, rate limits, and billing. Changing the text model did not change Gemini Live model settings.
