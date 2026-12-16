package db

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestWebSimSessionQueriesScopeByOrganisationAndStream(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	ctx := context.Background()
	mock.ExpectExec("INSERT INTO web_sim_sessions").WithArgs("web_sim_api_a", int64(7), int64(11), int64(9), "crm-12").WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, d.CreateWebSimSession(ctx, WebSimSession{StreamSid: "web_sim_api_a", OrgID: 7, CampaignID: 11, UserID: 9, ClientReference: "crm-12"}))
	mock.ExpectQuery("SELECT .* FROM web_sim_sessions WHERE org_id=\\? AND stream_sid=\\?").WithArgs(int64(7), "web_sim_api_a").
		WillReturnRows(sqlmock.NewRows([]string{"sid", "org", "campaign", "user", "ref", "status", "result", "error", "created"}).AddRow("web_sim_api_a", 7, 11, 9, "crm-12", "completed", []byte(`{"status":"completed"}`), "", time.Now()))
	session, err := d.GetWebSimSession(ctx, 7, "web_sim_api_a")
	require.NoError(t, err)
	require.Equal(t, "crm-12", session.ClientReference)
	require.JSONEq(t, `{"status":"completed"}`, string(session.Result))
	mock.ExpectExec("UPDATE web_sim_sessions SET status=\\?,error_message=\\? WHERE org_id=\\? AND stream_sid=\\? AND status NOT IN").WithArgs("processing", "", int64(7), "web_sim_api_a").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, d.SetWebSimSessionStatus(ctx, 7, "web_sim_api_a", "processing", ""))
	result := WebSimResult{StreamSid: "web_sim_api_a", CampaignID: 11, Ready: true, Status: "completed", Transcript: json.RawMessage(`[]`)}
	mock.ExpectExec("UPDATE web_sim_sessions SET status='completed',result_json=\\?,error_message='' WHERE org_id=\\? AND stream_sid=\\?").WithArgs(sqlmock.AnyArg(), int64(7), "web_sim_api_a").WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, d.CompleteWebSimSession(ctx, 7, result))
	require.NoError(t, mock.ExpectationsWereMet())
}
