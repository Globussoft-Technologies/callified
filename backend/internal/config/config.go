package config

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/caarlos0/env/v11"
)

// Config holds all environment variables for the Go audio service.
// Values mirror the Python .env file — shared with the FastAPI process.
type Config struct {
	// Server
	Port     int    `env:"GO_AUDIO_PORT" envDefault:"8001"`
	GRPCAddr string `env:"GRPC_ADDR"     envDefault:"localhost:50051"`

	// Redis
	RedisURL      string `env:"REDIS_URL"      envDefault:"redis://localhost:6379/1"`
	RedisPassword string `env:"REDIS_PASSWORD" envDefault:""`

	// MySQL (Phase 4 REST API)
	MySQLHost     string `env:"MYSQL_HOST"     envDefault:"localhost"`
	MySQLUser     string `env:"MYSQL_USER"     envDefault:"callified"`
	MySQLPassword string `env:"MYSQL_PASSWORD" envDefault:""`
	MySQLDatabase string `env:"MYSQL_DATABASE" envDefault:"callified_ai"`

	// JWT auth (shared secret with Python FastAPI)
	JWTSecret string `env:"JWT_SECRET_KEY"`

	// Subscription management
	SuperAdminEmail               string `env:"SUPER_ADMIN_EMAIL" envDefault:""` // Email allowed to manage subscriptions
	LoginTrustPrivateProxy        bool   `env:"LOGIN_TRUST_PRIVATE_PROXY" envDefault:"false"`
	SuperAdminEnableEmptyOrgPurge bool   `env:"SUPERADMIN_ENABLE_EMPTY_ORG_PURGE" envDefault:"false"`
	SupportEmail                  string `env:"SUPPORT_EMAIL"     envDefault:"support@callified.ai"` // Shown on subscription renewal prompts

	// LLM providers (Phase 0)
	GeminiAPIKey                  string `env:"GEMINI_API_KEY"`
	GeminiBaseURL                 string `env:"GEMINI_BASE_URL" envDefault:""`
	GeminiModel                   string `env:"GEMINI_MODEL"    envDefault:"gemini-2.5-flash"`
	GroqAPIKey                    string `env:"GROQ_API_KEY"`
	GroqModel                     string `env:"GROQ_MODEL"        envDefault:"llama-3.3-70b-versatile"`
	LLMProvider                   string `env:"LLM_PROVIDER"      envDefault:"gemini"`
	GeminiLiveAudioDiagnosticsDir string `env:"GEMINI_LIVE_AUDIO_DIAGNOSTICS_DIR" envDefault:""`
	GeminiLiveInputDiagnosticsDir string `env:"GEMINI_LIVE_INPUT_DIAGNOSTICS_DIR" envDefault:""`
	GeminiLiveInputGainEnabled    bool   `env:"GEMINI_LIVE_INPUT_GAIN_ENABLED" envDefault:"false"`
	GeminiLiveURL                 string `env:"GEMINI_LIVE_URL"`
	GeminiLiveAPIKey              string `env:"GEMINI_LIVE_API_KEY" envDefault:""`
	GeminiLiveAuthMode            string `env:"GEMINI_LIVE_AUTH_MODE" envDefault:"google_api_key"`
	GeminiLiveModel               string `env:"GEMINI_LIVE_MODEL" envDefault:"gemini-3.8-live"`
	GeminiLiveVoice               string `env:"GEMINI_LIVE_VOICE" envDefault:"en-in-csagent-12"`
	RAGServiceURL                 string `env:"RAG_SERVICE_URL"   envDefault:"http://rag-service:8002"`

	// Hush is opt-in until tested with the deployment's actual call recordings.
	HushEnabled bool   `env:"HUSH_ENABLED" envDefault:"false"`
	HushURL     string `env:"HUSH_URL" envDefault:"ws://hush:8003/process"`

	// Deepgram
	DeepgramAPIKey string `env:"DEEPGRAM_API_KEY"`

	// TTS providers
	ElevenLabsAPIKey string `env:"ELEVENLABS_API_KEY"`
	SarvamAPIKey     string `env:"SARVAM_API_KEY"`
	SmallestAPIKey   string `env:"SMALLEST_API_KEY"`

	// Recordings directory (local fallback when S3 is not configured)
	RecordingsDir string `env:"RECORDINGS_DIR" envDefault:"recordings"`

	// Object storage for recordings (S3 or Oracle Cloud — optional)
	S3Bucket           string `env:"S3_BUCKET"`
	S3Region           string `env:"S3_REGION"            envDefault:"ap-south-1"`
	AWSAccessKeyID     string `env:"AWS_ACCESS_KEY_ID"`
	AWSSecretAccessKey string `env:"AWS_SECRET_ACCESS_KEY"`
	// Oracle Cloud Object Storage (S3-compatible). When OCI_NAMESPACE is set,
	// the S3 client uses Oracle's endpoint and URL format instead of AWS.
	OCIEndpoint string `env:"OCI_ENDPOINT"`

	// OCI Object Storage for recordings (optional — if set, takes precedence over S3)
	OCIRegion          string `env:"OCI_REGION"`
	OCINamespace       string `env:"OCI_NAMESPACE"`
	OCIBucket          string `env:"OCI_BUCKET"`
	OCIAccessKeyID     string `env:"OCI_ACCESS_KEY_ID"`
	OCISecretAccessKey string `env:"OCI_SECRET_ACCESS_KEY"`

	// NAS recording storage for development deployments. When the hostname in
	// PUBLIC_SERVER_URL has a subdomain containing "test", recordings are written here over
	// SFTP instead of being uploaded to OCI.
	NASHost          string `env:"NAS_HOST"`
	NASPort          int    `env:"NAS_PORT" envDefault:"22"`
	NASUser          string `env:"NAS_USER"`
	NASPassword      string `env:"NAS_PASSWORD"`
	NASBasePath      string `env:"NAS_BASE_PATH"`
	NASHostKeySHA256 string `env:"NAS_HOST_KEY_SHA256"`

	// Knowledge-base uploads (PDFs/TXT/DOCX). Files are kept on disk so
	// users can preview/download what was indexed; the FAISS embeddings
	// live separately in the RAG service. Default sits under recordings/
	// because that directory is already a writable volume owned by the
	// audiod user — keeps deployments simple (no extra volume mount).
	KnowledgeDir string `env:"KNOWLEDGE_DIR" envDefault:"recordings/knowledge"`

	// Telephony — Phase 2
	TwilioAccountSID         string `env:"TWILIO_ACCOUNT_SID"`
	TwilioAuthToken          string `env:"TWILIO_AUTH_TOKEN"`
	TwilioPhone              string `env:"TWILIO_PHONE_NUMBER"`
	ExotelAPIKey             string `env:"EXOTEL_API_KEY"`
	ExotelAPIToken           string `env:"EXOTEL_API_TOKEN"`
	ExotelAccountSID         string `env:"EXOTEL_ACCOUNT_SID"`
	ExotelCallerID           string `env:"EXOTEL_CALLER_ID"`
	ExotelAppID              string `env:"EXOTEL_APP_ID"     envDefault:"1210468"`
	ExotelRegion             string `env:"EXOTEL_REGION"`
	ExotelSubdomain          string `env:"EXOTEL_SUBDOMAIN"`
	TataAPIEndpoint          string `env:"TATA_API_ENDPOINT" envDefault:"https://api-smartflo.tatateleservices.com/v1/click_to_call_support"`
	TataAPIKey               string `env:"TATA_API_KEY"`
	TataAPIToken             string `env:"TATA_API_TOKEN"`
	TataCallerID             string `env:"TATA_CALLER_ID"`
	TataAgentNumber          string `env:"TATA_AGENT_NUMBER"`
	TataDialplanTransferType string `env:"TATA_DIALPLAN_TRANSFER_TYPE"`
	TataDialplanTransferData string `env:"TATA_DIALPLAN_TRANSFER_DATA"`
	DefaultProvider          string `env:"DEFAULT_PROVIDER"  envDefault:"exotel"`
	PublicServerURL          string `env:"PUBLIC_SERVER_URL" envDefault:"http://localhost:8001"`

	// Billing (Phase 3B)
	RazorpayKeyID         string `env:"RAZORPAY_KEY_ID"`
	RazorpayKeySecret     string `env:"RAZORPAY_KEY_SECRET"`
	RazorpayWebhookSecret string `env:"RAZORPAY_WEBHOOK_SECRET"`

	// Email / SMTP (Phase 3B)
	SMTPHost     string `env:"SMTP_HOST"      envDefault:"smtp.gmail.com"`
	SMTPPort     int    `env:"SMTP_PORT"      envDefault:"587"`
	SMTPUser     string `env:"SMTP_USER"`
	SMTPPassword string `env:"SMTP_PASSWORD"`
	SMTPFromName string `env:"SMTP_FROM_NAME" envDefault:"Callified AI"`
	AppURL       string `env:"APP_URL"        envDefault:"https://test.callified.ai"`

	// WhatsApp (Phase 3C)
	MetaVerifyToken   string `env:"META_WHATSAPP_VERIFY_TOKEN"`
	MetaAppID         string `env:"META_APP_ID"`
	MetaAppSecret     string `env:"META_APP_SECRET"`
	MetaESConfigID    string `env:"META_ES_CONFIG_ID"`
	MetaAccessToken   string `env:"META_ACCESS_TOKEN"`
	MetaPhoneNumberID string `env:"META_PHONE_NUMBER_ID"`
	MetaGraphVersion  string `env:"META_GRAPH_VERSION" envDefault:"v18.0"`
	MetaDefaultOrgID  int64  `env:"META_DEFAULT_ORG_ID" envDefault:"1"`

	// SSO (JWT-based, single trusted issuer).
	//
	// External system signs a JWT and redirects the user to
	// /api/auth/sso/jwt?token=<jwt>. We verify the signature, mint our own
	// internal JWT, and bounce the user to the frontend with it.
	//
	// Verification key precedence:
	//   1) SSOPublicKeyPEM set → verify with RS256 (recommended for prod)
	//   2) SSOSharedSecret set → verify with HS256 (simpler for dev/internal)
	//   3) neither → /api/auth/sso/jwt returns 503 (SSO disabled)
	//
	// Issuer / Audience are validated when set — leave empty to skip those
	// checks. Frontend URL is where we redirect the browser after minting our
	// own token; appended with /sso/return?token=…&next=… so the SPA can
	// finish the handshake.
	SSOSharedSecret string `env:"SSO_SHARED_SECRET"`
	SSOPublicKeyPEM string `env:"SSO_PUBLIC_KEY_PEM"`
	SSOIssuer       string `env:"SSO_ISSUER"`
	SSOAudience     string `env:"SSO_AUDIENCE"`
	SSODefaultRole  string `env:"SSO_DEFAULT_ROLE" envDefault:"Agent"`
	SSOOrgRemap     string `env:"SSO_ORG_REMAP"`
	FrontendURL     string `env:"FRONTEND_URL"  envDefault:"http://localhost:5173"`
}

// IsTestDeployment checks for "test" in a subdomain of PUBLIC_SERVER_URL's
// hostname (for example, testgo2.callified.ai or qa-test.callified.ai).
// Paths, query strings, user information and the base domain do not select NAS.
func (c *Config) IsTestDeployment() bool {
	raw := strings.TrimSpace(c.PublicServerURL)
	if raw == "" {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		// Also accept a bare hostname in configuration.
		parsed, err = url.Parse("//" + raw)
		if err != nil {
			return false
		}
	}
	labels := strings.Split(strings.TrimSuffix(strings.ToLower(parsed.Hostname()), "."), ".")
	if len(labels) < 3 {
		return false
	}
	return strings.Contains(strings.Join(labels[:len(labels)-2], "."), "test")
}

// DSN returns a MySQL DSN string for database/sql.
func (c *Config) DSN() string {
	return fmt.Sprintf("%s:%s@tcp(%s:3306)/%s?parseTime=true&loc=UTC&charset=utf8mb4",
		c.MySQLUser, c.MySQLPassword, c.MySQLHost, c.MySQLDatabase)
}

// Load parses environment variables into Config.
func Load() (*Config, error) {
	cfg := &Config{}
	if err := env.Parse(cfg); err != nil {
		return nil, err
	}
	if cfg.JWTSecret == "" {
		return nil, fmt.Errorf("JWT_SECRET_KEY is required")
	}
	if len(cfg.JWTSecret) < 32 {
		return nil, fmt.Errorf("JWT_SECRET_KEY must be at least 32 characters long")
	}
	return cfg, nil
}
