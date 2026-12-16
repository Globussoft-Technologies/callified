package db

import (
	"context"
	"database/sql"
	"errors"
)

// Demo transcripts deliberately live outside call_transcripts/call_reviews.
// Production reports cannot count them even when they use the same campaign.
const webSimTranscriptsSchema = `CREATE TABLE IF NOT EXISTS web_sim_transcripts (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 org_id BIGINT NOT NULL,
 stream_sid VARCHAR(128) NOT NULL,
 campaign_id BIGINT NOT NULL DEFAULT 0,
 transcript LONGTEXT NOT NULL,
 recording_url TEXT NULL,
 tts_language VARCHAR(16) NOT NULL DEFAULT '',
 duration_s FLOAT NOT NULL DEFAULT 0,
 created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 UNIQUE KEY uq_web_sim_transcript (org_id,stream_sid)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`

func (d *DB) SaveWebSimTranscript(ctx context.Context, t Transcript) (int64, error) {
	res, err := d.pool.ExecContext(ctx, `INSERT INTO web_sim_transcripts (org_id,stream_sid,campaign_id,transcript,recording_url,tts_language,duration_s) VALUES (?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE id=LAST_INSERT_ID(id),transcript=VALUES(transcript),recording_url=VALUES(recording_url),tts_language=VALUES(tts_language),duration_s=VALUES(duration_s)`,
		t.OrgID, t.CallSid, t.CampaignID, string(t.Transcript), nullString(t.RecordingURL), t.TTSLanguage, t.CallDurationS)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) GetWebSimTranscript(ctx context.Context, orgID int64, streamSid string) (*Transcript, error) {
	return scanWebSimTranscript(d.pool.QueryRowContext(ctx, `SELECT id,org_id,campaign_id,stream_sid,transcript,COALESCE(recording_url,''),tts_language,duration_s,DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s') FROM web_sim_transcripts WHERE org_id=? AND stream_sid=?`, orgID, streamSid))
}

func (d *DB) getWebSimTranscriptByRecordingURL(orgID int64, recordingURL string) (*Transcript, error) {
	return scanWebSimTranscript(d.pool.QueryRow(`SELECT id,org_id,campaign_id,stream_sid,transcript,COALESCE(recording_url,''),tts_language,duration_s,DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s') FROM web_sim_transcripts WHERE org_id=? AND recording_url=?`, orgID, recordingURL))
}

func scanWebSimTranscript(row *sql.Row) (*Transcript, error) {
	var t Transcript
	var raw []byte
	err := row.Scan(&t.ID, &t.OrgID, &t.CampaignID, &t.CallSid, &raw, &t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	t.Transcript = raw
	return &t, err
}
