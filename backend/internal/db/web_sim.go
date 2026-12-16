package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const webSimSessionsSchema = `CREATE TABLE IF NOT EXISTS web_sim_sessions (
 stream_sid VARCHAR(128) NOT NULL PRIMARY KEY,
 org_id BIGINT NOT NULL,
 campaign_id BIGINT NOT NULL DEFAULT 0,
 user_id BIGINT NOT NULL,
 client_reference VARCHAR(128) NOT NULL DEFAULT '',
 status VARCHAR(24) NOT NULL DEFAULT 'created',
 result_json LONGTEXT NULL,
 error_message VARCHAR(255) NOT NULL DEFAULT '',
 created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
 INDEX idx_web_sim_org_campaign (org_id, campaign_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`

// WebSimSession persists identity and final results independently of any lead.
type WebSimSession struct {
	StreamSid       string
	OrgID           int64
	CampaignID      int64
	UserID          int64
	ClientReference string
	Status          string
	Result          json.RawMessage
	Error           string
	CreatedAt       time.Time
}

// WebSimResult is the shared contract for result retrieval and call.completed.
type WebSimResult struct {
	IsDemo             bool            `json:"is_demo"`
	TranscriptSource   string          `json:"transcript_source"`
	Language           string          `json:"language"`
	Score              *float64        `json:"score"`
	QualityScore       *float64        `json:"quality_score"`
	LeadVerdict        string          `json:"lead_verdict"`
	WhatWentWell       string          `json:"what_went_well"`
	WhatWentWrong      string          `json:"what_went_wrong"`
	StreamSid          string          `json:"stream_sid"`
	CampaignID         int64           `json:"campaign_id"`
	UserID             int64           `json:"user_id"`
	ClientReference    string          `json:"client_reference,omitempty"`
	Status             string          `json:"status"`
	Ready              bool            `json:"ready"`
	TranscriptID       int64           `json:"transcript_id"`
	Transcript         json.RawMessage `json:"transcript"`
	Summary            string          `json:"summary"`
	RecordingURL       string          `json:"recording_url"`
	RecordingAvailable bool            `json:"recording_available"`
	DurationS          float32         `json:"duration_s"`
	Sentiment          string          `json:"sentiment"`
	CallOutcome        string          `json:"call_outcome"`
	AppointmentBooked  bool            `json:"appointment_booked"`
	Disposition        string          `json:"disposition"`
	AnalysisStatus     string          `json:"analysis_status"`
	Conclusion         *CallReview     `json:"conclusion"`
	Error              string          `json:"error,omitempty"`
}

func (d *DB) EnsureWebSimSessionsTable() error {
	_, err := d.pool.Exec(webSimSessionsSchema)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(webSimTranscriptsSchema)
	return err
}

func (d *DB) CreateWebSimSession(ctx context.Context, s WebSimSession) error {
	_, err := d.pool.ExecContext(ctx, `INSERT INTO web_sim_sessions (stream_sid,org_id,campaign_id,user_id,client_reference) VALUES (?,?,?,?,?)`,
		s.StreamSid, s.OrgID, s.CampaignID, s.UserID, s.ClientReference)
	return err
}

func (d *DB) GetWebSimSession(ctx context.Context, orgID int64, streamSid string) (*WebSimSession, error) {
	var s WebSimSession
	err := d.pool.QueryRowContext(ctx, `SELECT stream_sid,org_id,campaign_id,user_id,client_reference,status,COALESCE(result_json,''),error_message,created_at FROM web_sim_sessions WHERE org_id=? AND stream_sid=?`, orgID, streamSid).
		Scan(&s.StreamSid, &s.OrgID, &s.CampaignID, &s.UserID, &s.ClientReference, &s.Status, &s.Result, &s.Error, &s.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &s, err
}

func (d *DB) SetWebSimSessionStatus(ctx context.Context, orgID int64, streamSid, status, message string) error {
	_, err := d.pool.ExecContext(ctx, `UPDATE web_sim_sessions SET status=?,error_message=? WHERE org_id=? AND stream_sid=? AND status NOT IN ('completed','failed')`, status, message, orgID, streamSid)
	return err
}

func (d *DB) CompleteWebSimSession(ctx context.Context, orgID int64, result WebSimResult) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	updated, err := d.pool.ExecContext(ctx, `UPDATE web_sim_sessions SET status='completed',result_json=?,error_message='' WHERE org_id=? AND stream_sid=?`, string(data), orgID, result.StreamSid)
	if err != nil {
		return err
	}
	count, err := updated.RowsAffected()
	if err != nil || count > 0 {
		return err
	}
	// MySQL can report zero changed rows for an identical repeated result.
	session, err := d.GetWebSimSession(ctx, orgID, result.StreamSid)
	if err != nil {
		return err
	}
	if session == nil || session.Status != "completed" {
		return sql.ErrNoRows
	}
	return nil
}
