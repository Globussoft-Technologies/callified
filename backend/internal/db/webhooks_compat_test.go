package db

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

func TestWebhookRegistrationSupportsRequiredPythonColumns(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectExec("INSERT INTO webhooks").WithArgs(int64(7), "https://crm.example/callback", "call.completed", "secret").
		WillReturnError(&mysql.MySQLError{Number: 1364, Message: "Field 'events' doesn't have a default value"})
	mock.ExpectExec("INSERT INTO webhooks .*events,secret,is_active").WithArgs(int64(7), "https://crm.example/callback", "call.completed", "secret", `["call.completed"]`, "secret").WillReturnResult(sqlmock.NewResult(15, 1))
	id, err := d.CreateWebhook(7, "https://crm.example/callback", "call.completed", "secret")
	require.NoError(t, err)
	require.EqualValues(t, 15, id)
	mock.ExpectExec("INSERT INTO webhook_logs").WithArgs(int64(15), "call.completed", 503, "HTTP 503").WillReturnError(&mysql.MySQLError{Number: 1364, Message: "Field 'payload' doesn't have a default value"})
	mock.ExpectExec("INSERT INTO webhook_logs .*JSON_OBJECT").WithArgs(int64(15), "call.completed", 503, "HTTP 503", 503, "HTTP 503").WillReturnResult(sqlmock.NewResult(1, 1))
	require.NoError(t, d.LogWebhookDelivery(15, "call.completed", 503, "HTTP 503"))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWebhookModernSchemaNeedsNoLegacyFallback(t *testing.T) {
	pool, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer pool.Close()
	d := &DB{pool: pool}
	mock.ExpectExec("INSERT INTO webhooks").WithArgs(int64(7), "https://crm.example/callback", "call.completed", "secret").WillReturnResult(sqlmock.NewResult(1, 1))
	_, err = d.CreateWebhook(7, "https://crm.example/callback", "call.completed", "secret")
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
