package db

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestDemoTranscriptUsesSeparateTablesAndOrgScopedRecordingAccess(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	tx := Transcript{OrgID: 7, CampaignID: 11, CallSid: "web_sim_api_demo", Transcript: []byte(`[]`), RecordingURL: "/api/recordings/demo.wav", TTSLanguage: "en", CallDurationS: 3}
	mock.ExpectExec("INSERT INTO web_sim_transcripts").WithArgs(int64(7), tx.CallSid, int64(11), "[]", tx.RecordingURL, "en", float32(3)).WillReturnResult(sqlmock.NewResult(17, 1))
	id, err := d.SaveWebSimTranscript(context.Background(), tx)
	require.NoError(t, err)
	require.EqualValues(t, 17, id)
	mock.ExpectQuery("FROM call_transcripts").WithArgs(int64(7), tx.RecordingURL).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("FROM call_logs cl").WithArgs(int64(7), tx.RecordingURL).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery("FROM web_sim_transcripts WHERE org_id=\\? AND recording_url=\\?").WithArgs(int64(7), tx.RecordingURL).
		WillReturnRows(sqlmock.NewRows([]string{"id", "org", "campaign", "sid", "text", "url", "lang", "duration", "created"}).AddRow(17, 7, 11, tx.CallSid, "[]", tx.RecordingURL, "en", 3, "2026-12-16 12:00:00"))
	got, err := d.GetTranscriptByRecordingURL(7, tx.RecordingURL)
	require.NoError(t, err)
	require.EqualValues(t, 17, got.ID)
	require.Zero(t, got.LeadID)
	require.NoError(t, mock.ExpectationsWereMet())
}
