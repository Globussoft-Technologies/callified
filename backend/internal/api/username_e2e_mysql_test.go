package api

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/globussoft/callified-backend/internal/callguard"
	"github.com/globussoft/callified-backend/internal/config"
	"github.com/globussoft/callified-backend/internal/db"
	"github.com/globussoft/callified-backend/internal/dial"
	rstore "github.com/globussoft/callified-backend/internal/redis"
	"github.com/go-sql-driver/mysql"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// Creates and drops an isolated schema; never uses an existing tenant database.
func TestOptionalUsernameEndToEndMySQL(t *testing.T) {
	dsn := os.Getenv("CALLIFIED_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("CALLIFIED_TEST_MYSQL_DSN not configured")
	}
	mc, err := mysql.ParseDSN(dsn)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(mc.Addr, "127.0.0.1:") || strings.HasPrefix(mc.Addr, "localhost:"), "this fixture must use a local disposable MySQL server")
	mc.DBName = ""
	mc.ParseTime = true
	adminDB, err := sql.Open("mysql", mc.FormatDSN())
	require.NoError(t, err)
	defer adminDB.Close()
	schema := fmt.Sprintf("callified_username_e2e_%d", time.Now().UnixNano())
	_, err = adminDB.Exec("CREATE DATABASE `" + schema + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	require.NoError(t, err)
	defer adminDB.Exec("DROP DATABASE `" + schema + "`")
	mc.DBName = schema
	pool, err := sql.Open("mysql", mc.FormatDSN())
	require.NoError(t, err)
	defer pool.Close()
	// Minimal legacy core tables. The real startup migrations extend these.
	for _, q := range []string{
		`CREATE TABLE users (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,email VARCHAR(255) UNIQUE NOT NULL,password_hash VARCHAR(255) NOT NULL,full_name VARCHAR(255),role VARCHAR(50),manager_id BIGINT NULL,is_active BOOLEAN NOT NULL DEFAULT 1,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE organizations (id INT AUTO_INCREMENT PRIMARY KEY,name VARCHAR(255),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,custom_system_prompt TEXT,system_prompt_mode VARCHAR(16) DEFAULT 'replace',tts_provider VARCHAR(50),tts_voice_id VARCHAR(100),tts_language VARCHAR(10),timezone VARCHAR(100) DEFAULT 'Asia/Kolkata',onboarding_completed BOOLEAN DEFAULT 1)`,
		`CREATE TABLE products (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,name VARCHAR(255),website_url TEXT,scraped_info LONGTEXT,manual_notes LONGTEXT,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE campaigns (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,product_id INT,name VARCHAR(255),status VARCHAR(50),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE org_exotel_accounts (id BIGINT AUTO_INCREMENT PRIMARY KEY,org_id BIGINT,user_id BIGINT,provider VARCHAR(50),name VARCHAR(255),api_key VARCHAR(512),api_token TEXT,api_secret VARCHAR(512),account_sid VARCHAR(255),caller_id VARCHAR(50),app_id VARCHAR(255),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE leads (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,first_name VARCHAR(255),last_name VARCHAR(255),phone VARCHAR(50))`,
		`CREATE TABLE campaign_leads (campaign_id INT,lead_id INT)`,
		`CREATE TABLE call_logs (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,lead_id INT,campaign_id INT,call_sid VARCHAR(255),status VARCHAR(50),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE call_transcripts (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,lead_id INT,campaign_id INT,transcript JSON,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE call_reviews (id INT AUTO_INCREMENT PRIMARY KEY,org_id INT,transcript_id INT,appointment_booked BOOLEAN DEFAULT 0)`,
		`CREATE TABLE org_credits (org_id BIGINT PRIMARY KEY,balance_paise BIGINT DEFAULT 0,rate_per_min_paise INT DEFAULT 500,updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP)`,
		`CREATE TABLE credit_transactions (id BIGINT AUTO_INCREMENT PRIMARY KEY,org_id BIGINT,delta_paise BIGINT,balance_after_paise BIGINT,type VARCHAR(32),reference VARCHAR(255),call_duration_s FLOAT,rate_per_min_paise INT,notes VARCHAR(255),created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)`,
	} {
		_, err = pool.Exec(q)
		require.NoError(t, err, q)
	}
	database, err := db.New(mc.FormatDSN())
	require.NoError(t, err)
	defer database.Close()
	for _, name := range []string{"QA Operator", "QA Alpha", "QA Beta"} {
		_, err = pool.Exec("INSERT INTO organizations (name) VALUES (?)", name)
		require.NoError(t, err)
	}
	const password = "Local-E2E-Username-Only-2026!"
	hash, err := db.HashPassword(password)
	require.NoError(t, err)
	for _, u := range []struct {
		email, role string
		org         int64
	}{{"super@example.invalid", "SuperAdmin", 1}, {"admin@example.invalid", "Admin", 2}, {"other@example.invalid", "Admin", 3}} {
		_, err = database.CreateUser(u.email, hash, "QA Account", u.role, u.org)
		require.NoError(t, err)
		if u.role == "Admin" {
			_, err = database.SaveAuditedAdminSubscription(context.Background(), 1, u.org, u.email, time.Now().Add(24*time.Hour), "standard", true, nil)
			require.NoError(t, err)
		}
	}
	smtpListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer smtpListener.Close()
	var mailMu sync.Mutex
	mailCount := 0
	go func() {
		for {
			c, e := smtpListener.Accept()
			if e != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				reader := bufio.NewReader(c)
				fmt.Fprint(c, "220 localhost ESMTP\r\n")
				for {
					line, e := reader.ReadString('\n')
					if e != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						fmt.Fprint(c, "250-localhost\r\n250 AUTH PLAIN\r\n")
					case strings.HasPrefix(line, "AUTH"):
						fmt.Fprint(c, "235 authenticated\r\n")
					case strings.HasPrefix(line, "DATA"):
						fmt.Fprint(c, "354 continue\r\n")
						for {
							line, e = reader.ReadString('\n')
							if e != nil {
								return
							}
							if line == ".\r\n" {
								break
							}
						}
						mailMu.Lock()
						mailCount++
						mailMu.Unlock()
						fmt.Fprint(c, "250 queued\r\n")
					case strings.HasPrefix(line, "QUIT"):
						fmt.Fprint(c, "221 bye\r\n")
						return
					default:
						fmt.Fprint(c, "250 ok\r\n")
					}
				}
			}(c)
		}
	}()
	smtpPort := smtpListener.Addr().(*net.TCPAddr).Port
	cfg := &config.Config{JWTSecret: "local-username-e2e-signing-secret-for-tests-only", SuperAdminEmail: "super@example.invalid", SMTPHost: "127.0.0.1", SMTPPort: smtpPort, SMTPUser: "sender@example.invalid", SMTPPassword: "local-fixture-only", AppURL: "http://localhost", PublicServerURL: "http://localhost"}
	srv := New(database, cfg, rstore.New("", zap.NewNop()), nil, nil, zap.NewNop())
	mux := http.NewServeMux()
	srv.RegisterRoutes(mux)
	if dist := os.Getenv("CALLIFIED_USERNAME_E2E_DIST"); dist != "" {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			file := filepath.Join(dist, filepath.Clean("/"+r.URL.Path))
			if stat, e := os.Stat(file); e == nil && !stat.IsDir() {
				http.ServeFile(w, r, file)
			} else {
				http.ServeFile(w, r, filepath.Join(dist, "index.html"))
			}
		})
	}
	httpServer := httptest.NewServer(mux)
	defer httpServer.Close()
	request := func(method, path string, body any, token string) (int, map[string]any) {
		var data io.Reader
		if body != nil {
			raw, e := json.Marshal(body)
			require.NoError(t, e)
			data = bytes.NewReader(raw)
		}
		req, e := http.NewRequest(method, httpServer.URL+path, data)
		require.NoError(t, e)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, e := http.DefaultClient.Do(req)
		require.NoError(t, e)
		defer res.Body.Close()
		raw, e := io.ReadAll(res.Body)
		require.NoError(t, e)
		var decoded map[string]any
		_ = json.Unmarshal(raw, &decoded)
		if res.StatusCode >= 500 {
			t.Logf("%s %s: %s", method, path, raw)
		}
		return res.StatusCode, decoded
	}
	login := func(identifier string, want int) map[string]any {
		code, data := request("POST", "/api/auth/login", map[string]any{"email": identifier, "password": password}, "")
		require.Equal(t, want, code, "login %s: %v", identifier, data)
		return data
	}
	at := login("admin@example.invalid", 200)["access_token"].(string)
	st := login("super@example.invalid", 200)["access_token"].(string)
	create := func(email, username string, token string, want int) int64 {
		code, data := request("POST", "/api/users", map[string]any{"email": email, "username": username, "password": password, "full_name": "QA Agent", "role": "Agent"}, token)
		require.Equal(t, want, code, "create: %v", data)
		if want == 201 {
			return int64(data["id"].(float64))
		}
		return 0
	}
	id := create("agent@example.invalid", "First.Agent", at, 201)
	first := login("FIRST.AGENT", 200)
	emailLogin := login("agent@example.invalid", 200)
	require.Equal(t, first["user"].(map[string]any)["id"], emailLogin["user"].(map[string]any)["id"])
	require.Equal(t, "first.agent", first["user"].(map[string]any)["username"])
	otherToken := login("other@example.invalid", 200)["access_token"].(string)
	create("duplicate@example.invalid", "FIRST.AGENT", otherToken, 409)
	duplicate, err := database.GetUserByEmail("duplicate@example.invalid")
	require.NoError(t, err)
	require.Nil(t, duplicate)
	create("emailonly@example.invalid", "", at, 201)
	login("emailonly@example.invalid", 200)
	code, data := request("PUT", "/api/users/"+strconv.FormatInt(id, 10), map[string]any{"username": "Changed.Agent"}, at)
	require.Equal(t, 200, code, data)
	login("first.agent", 401)
	login("changed.agent", 200)
	login("agent@example.invalid", 200)
	code, data = request("PUT", "/api/users/"+strconv.FormatInt(id, 10), map[string]any{"username": ""}, at)
	require.Equal(t, 200, code, data)
	login("changed.agent", 401)
	login("agent@example.invalid", 200)
	second := create("second@example.invalid", "taken.name", at, 201)
	code, data = request("PUT", "/api/users/"+strconv.FormatInt(id, 10), map[string]any{"username": "taken.name", "full_name": "Should Not Save"}, at)
	require.Equal(t, 409, code, data)
	target, err := database.GetUserByEmail("agent@example.invalid")
	require.NoError(t, err)
	require.Equal(t, "QA Agent", target.FullName)
	code, _ = request("PUT", "/api/users/"+strconv.FormatInt(second, 10), map[string]any{"username": "steal.name"}, otherToken)
	require.Equal(t, 404, code)
	code, data = request("POST", "/api/team/invite", map[string]any{"email": "team@example.invalid", "username": "team.name", "password": password, "full_name": "QA Team", "role": "Agent"}, at)
	require.Equal(t, 201, code, data)
	login("team.name", 200)
	// Real CSV parser, real unique indexes, with and without the optional column.
	for _, tc := range []struct {
		text    string
		created int
	}{{"full_name,email,password,role,username\nCSV,csv@example.invalid," + password + ",Agent,csv.name\nDuplicate,csvdupe@example.invalid," + password + ",Agent,TAKEN.NAME\n", 1}, {"full_name,email,password,role\nLegacy,legacy@example.invalid," + password + ",Agent\n", 1}} {
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		f, e := writer.CreateFormFile("file", "users.csv")
		require.NoError(t, e)
		_, e = io.WriteString(f, tc.text)
		require.NoError(t, e)
		require.NoError(t, writer.Close())
		req, e := http.NewRequest("POST", httpServer.URL+"/api/team/import-csv", &buf)
		require.NoError(t, e)
		req.Header.Set("Authorization", "Bearer "+at)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		res, e := http.DefaultClient.Do(req)
		require.NoError(t, e)
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		var result map[string]any
		require.NoError(t, json.Unmarshal(raw, &result), string(raw))
		require.Equal(t, 200, res.StatusCode, string(raw))
		require.EqualValues(t, tc.created, result["created"], string(raw))
	}
	login("csv.name", 200)
	login("legacy@example.invalid", 200)
	// Direct admin creation does not depend on SMTP or create an invitation.
	direct := map[string]any{"name": "QA Direct Admin", "email": "direct@example.invalid", "username": "direct.admin", "password": password, "send_invitation": false, "admin_password": password}
	originalEmailService := srv.emailSvc
	srv.emailSvc = nil
	code, data = request("POST", "/api/admin/organizations/2/admins/invite", direct, st)
	srv.emailSvc = originalEmailService
	require.Equal(t, 201, code, data)
	directLogin := login("direct.admin", 200)
	login("direct@example.invalid", 200)
	directID := int64(directLogin["user"].(map[string]any)["id"].(float64))
	directToken := directLogin["access_token"].(string)
	adminPath := fmt.Sprintf("/api/admin/organizations/2/admins/%d", directID)
	userPath := fmt.Sprintf("/api/users/%d", directID)
	code, data = request("POST", adminPath+"/revoke-access", map[string]any{"password": password}, st)
	require.Equal(t, 200, code, data)
	for _, operation := range []struct {
		method, path string
		body         any
	}{
		{"POST", userPath + "/toggle-active", map[string]any{"is_active": true}},
		{"PUT", userPath, map[string]any{"is_active": true}},
		{"DELETE", userPath, nil},
	} {
		code, data = request(operation.method, operation.path, operation.body, at)
		require.Equal(t, 403, code, data)
	}
	login("direct.admin", 401)
	code, data = request("POST", adminPath+"/restore-access", map[string]any{"password": password}, st)
	require.Equal(t, 200, code, data)
	code, data = request("GET", "/api/auth/me", nil, directToken)
	require.Equal(t, 401, code, data)
	login("direct.admin", 200)
	var pending int
	require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM team_invites WHERE email=?", "direct@example.invalid").Scan(&pending))
	require.Zero(t, pending)
	code, _ = request("POST", "/api/admin/organizations/2/admins/invite", direct, st)
	require.Equal(t, 409, code)
	direct["email"] = "directblank@example.invalid"
	direct["username"] = ""
	code, data = request("POST", "/api/admin/organizations/2/admins/invite", direct, st)
	require.Equal(t, 201, code, data)
	login("directblank@example.invalid", 200)
	direct["email"] = "directmissing@example.invalid"
	direct["admin_password"] = ""
	code, _ = request("POST", "/api/admin/organizations/2/admins/invite", direct, st)
	require.Equal(t, 400, code)
	direct["admin_password"] = password
	direct["password"] = "wrong-password"
	code, _ = request("POST", "/api/admin/organizations/2/admins/invite", direct, st)
	require.Equal(t, 403, code)
	// Superadmin assignment, local SMTP delivery and public acceptance.
	code, data = request("POST", "/api/admin/organizations/2/admins/invite", map[string]any{"name": "QA Invited", "email": "invited@example.invalid", "username": "invited.admin", "password": password}, st)
	require.Equal(t, 200, code, data)
	var inviteToken string
	require.NoError(t, pool.QueryRow("SELECT token FROM team_invites WHERE email=?", "invited@example.invalid").Scan(&inviteToken))
	code, data = request("POST", "/api/invite/"+inviteToken+"/accept", map[string]any{"password": password}, "")
	require.Equal(t, 200, code, data)
	login("invited.admin", 200)
	code, _ = request("POST", "/api/invite/"+inviteToken+"/accept", map[string]any{"password": password}, "")
	require.Equal(t, 410, code)
	code, data = request("POST", "/api/admin/organizations/2/admins/invite", map[string]any{"name": "QA Email Only", "email": "invitedblank@example.invalid", "password": password}, st)
	require.Equal(t, 200, code, data)
	require.NoError(t, pool.QueryRow("SELECT token FROM team_invites WHERE email=?", "invitedblank@example.invalid").Scan(&inviteToken))
	code, data = request("POST", "/api/invite/"+inviteToken+"/accept", map[string]any{"password": password}, "")
	require.Equal(t, 200, code, data)
	login("invitedblank@example.invalid", 200)
	mailMu.Lock()
	require.Equal(t, 2, mailCount)
	mailMu.Unlock()
	// Both aliases must share the same password-failure budget.
	for i := 0; i < 3; i++ {
		for _, alias := range []string{"taken.name", "second@example.invalid"} {
			code, _ = request("POST", "/api/auth/login", map[string]any{"email": alias, "password": "wrong"}, "")
			if i == 2 {
				require.Equal(t, 429, code)
			} else {
				require.Equal(t, 401, code)
			}
		}
	}
	srv.loginLimiter = newLoginRateLimiter() // independent scenario after intentional rate-limit exhaustion
	// Username lifecycle: deletion, cancellation, expiry and live reservation safety.
	deletedID := create("deleted@example.invalid", "deleted.alias", at, 201)
	require.NoError(t, database.DeleteUser(deletedID, 3)) // wrong tenant must do nothing
	login("deleted.alias", 200)
	require.NoError(t, database.DeleteUser(deletedID, 2))
	login("deleted.alias", 401)
	create("deleted@example.invalid", "", at, 201)
	require.Equal(t, "", login("deleted@example.invalid", 200)["user"].(map[string]any)["username"])
	login("deleted.alias", 401)
	create("reused@example.invalid", "deleted.alias", otherToken, 201)
	login("deleted.alias", 200)
	seedReservation := func(addr, alias string, live bool) int64 {
		expiry := time.Now().Add(time.Hour)
		if !live {
			expiry = time.Now().Add(-time.Hour)
		}
		result, e := pool.Exec("INSERT INTO team_invites (org_id,email,full_name,role,token,expires_at) VALUES (2,?,'QA Pending','Admin',?,?)", addr, "fixture-"+alias, expiry)
		require.NoError(t, e)
		id, e := result.LastInsertId()
		require.NoError(t, e)
		_, e = pool.Exec("INSERT INTO account_usernames (email,username) VALUES (?,?)", addr, alias)
		require.NoError(t, e)
		return id
	}
	cancelID := seedReservation("cancelled@example.invalid", "cancelled.alias", true)
	require.NoError(t, database.DeleteTeamInvite(cancelID, 3)) // no access to another tenant's invitation
	create("blockedcancel@example.invalid", "cancelled.alias", otherToken, 409)
	require.NoError(t, database.DeleteTeamInvite(cancelID, 2))
	create("cancelreuse@example.invalid", "cancelled.alias", otherToken, 201)
	seedReservation("expired@example.invalid", "expired.alias", false)
	create("expiryreuse@example.invalid", "expired.alias", otherToken, 201)
	login("expired.alias", 200)
	seedReservation("expiredblank@example.invalid", "expired.blank", false)
	create("expiredblank@example.invalid", "", at, 201)
	require.Empty(t, login("expiredblank@example.invalid", 200)["user"].(map[string]any)["username"])
	login("expired.blank", 401)
	seedReservation("liveinvite@example.invalid", "live.alias", true)
	create("liveconflict@example.invalid", "live.alias", otherToken, 409)
	// Cancelling an old invite must not delete a current account's alias.
	activeID := create("activeinvite@example.invalid", "active.alias", at, 201)
	require.Positive(t, activeID)
	result, e := pool.Exec("INSERT INTO team_invites (org_id,email,role,token,expires_at) VALUES (2,'activeinvite@example.invalid','Admin','old-fixture',DATE_ADD(NOW(),INTERVAL 1 HOUR))")
	require.NoError(t, e)
	oldInviteID, e := result.LastInsertId()
	require.NoError(t, e)
	require.NoError(t, database.DeleteTeamInvite(oldInviteID, 2))
	login("active.alias", 200)
	// Restart cleanup repairs mappings left behind by the previous version.
	_, e = pool.Exec("INSERT INTO account_usernames (email,username) VALUES ('orphan@example.invalid','orphan.alias')")
	require.NoError(t, e)
	seedReservation("startupexpired@example.invalid", "startup.expired", false)
	reopened, e := db.New(mc.FormatDSN())
	require.NoError(t, e)
	require.NoError(t, reopened.Close())
	var remaining int
	require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM account_usernames WHERE username IN ('orphan.alias','startup.expired')").Scan(&remaining))
	require.Zero(t, remaining)
	require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM account_usernames WHERE username IN ('active.alias','live.alias')").Scan(&remaining))
	require.Equal(t, 2, remaining)
	t.Run("superadmin deletes only the selected tenant admin", func(t *testing.T) {
		_, err := pool.Exec("INSERT INTO organizations (id,name) VALUES (40,'Delete Admin Fixture'),(41,'Last Admin Fixture')")
		require.NoError(t, err)
		target, err := database.CreateUser("remove-admin@example.invalid", hash, "Remove Admin", "Admin", 40)
		require.NoError(t, err)
		spare, err := database.CreateUser("keep-admin@example.invalid", hash, "Keep Admin", "Admin", 40)
		require.NoError(t, err)
		last, err := database.CreateUser("last-admin@example.invalid", hash, "Last Admin", "Admin", 41)
		require.NoError(t, err)
		_, err = pool.Exec("INSERT INTO account_usernames(email,username) VALUES ('remove-admin@example.invalid','remove.admin')")
		require.NoError(t, err)
		_, err = database.SaveAuditedAdminSubscription(context.Background(), 1, 40, "remove-admin@example.invalid", time.Now().Add(time.Hour), "standard", true, nil)
		require.NoError(t, err)
		oldToken := login("remove.admin", 200)["access_token"].(string)
		legacy, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: "remove-admin@example.invalid", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}, OrgID: 40, Role: "Admin"}).SignedString([]byte(srv.cfg.JWTSecret))
		require.NoError(t, err)
		path := fmt.Sprintf("/api/admin/organizations/40/admins/%d", target)
		body := map[string]any{"password": password}
		for _, tc := range []struct {
			token, path string
			body        any
			want        int
		}{
			{"", path, body, 401}, {at, path, body, 403}, {st, path, nil, 400},
			{st, path, map[string]any{"password": "incorrect"}, 403},
			{st, fmt.Sprintf("/api/admin/organizations/41/admins/%d", target), body, 404},
			{st, "/api/admin/organizations/1/admins/1", body, 403},
			{st, fmt.Sprintf("/api/admin/organizations/41/admins/%d", last), body, 409},
		} {
			code, data := request("DELETE", tc.path, tc.body, tc.token)
			require.Equal(t, tc.want, code, data)
		}
		code, data := request("DELETE", path, body, st)
		require.Equal(t, 409, code, data)
		require.NoError(t, database.TransferTenantAdminSubscription(context.Background(), 40, target, spare, 1))
		result, err := pool.Exec("INSERT INTO org_exotel_accounts(org_id,user_id,provider,name,api_key,api_token) VALUES (40,?,'tata','Personal synthetic account','synthetic','synthetic')", target)
		require.NoError(t, err)
		accountID, err := result.LastInsertId()
		require.NoError(t, err)
		code, data = request("DELETE", path, body, st)
		require.Equal(t, 409, code, data)
		_, err = pool.Exec("DELETE FROM org_exotel_accounts WHERE id=? AND org_id=40", accountID)
		require.NoError(t, err)
		_, err = pool.Exec("INSERT INTO password_reset_tokens(user_id,token,expires_at) VALUES (?,'delete-admin-synthetic-reset',DATE_ADD(NOW(),INTERVAL 1 HOUR))", target)
		require.NoError(t, err)
		_, err = pool.Exec("CREATE TRIGGER fail_admin_delete_audit BEFORE INSERT ON superadmin_audit_events FOR EACH ROW BEGIN IF NEW.action LIKE 'admin.deleted:%' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='synthetic audit failure'; END IF; END")
		require.NoError(t, err)
		code, _ = request("DELETE", path, body, st)
		require.Equal(t, 500, code)
		code, _ = request("GET", "/api/auth/me", nil, oldToken)
		require.Equal(t, 200, code)
		_, err = pool.Exec("DROP TRIGGER fail_admin_delete_audit")
		require.NoError(t, err)
		code, data = request("DELETE", path, body, st)
		require.Equal(t, 200, code, data)
		require.Equal(t, true, data["admin_deleted"])
		removed, err := database.GetUserByEmail("remove-admin@example.invalid")
		require.NoError(t, err)
		require.Nil(t, removed)
		require.False(t, database.UserSessionValid(context.Background(), target, 0))
		var count int
		require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM password_reset_tokens WHERE user_id=?", target).Scan(&count))
		require.Zero(t, count)
		require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM account_usernames WHERE email='remove-admin@example.invalid'").Scan(&count))
		require.Zero(t, count)
		require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM users WHERE id=? AND org_id=40", spare).Scan(&count))
		require.Equal(t, 1, count)
		require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM admin_subscription_owners WHERE owner_user_id=? AND owner_org_id=40", spare).Scan(&count))
		require.Equal(t, 1, count)
		code, _ = request("GET", "/api/auth/me", nil, oldToken)
		require.Equal(t, 401, code)
		code, _ = request("DELETE", path, body, st)
		require.Equal(t, 404, code)
		recreated, err := database.CreateUser("remove-admin@example.invalid", hash, "Recreated Admin", "Admin", 40)
		require.NoError(t, err)
		require.NotEqual(t, target, recreated)
		fresh, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwtClaims{RegisteredClaims: jwt.RegisteredClaims{Subject: "remove-admin@example.invalid", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}, OrgID: 40, UserID: recreated, Role: "Admin"}).SignedString([]byte(srv.cfg.JWTSecret))
		require.NoError(t, err)
		code, _ = request("GET", "/api/auth/me", nil, fresh)
		require.Equal(t, 200, code)
		code, _ = request("GET", "/api/auth/me", nil, oldToken)
		require.Equal(t, 401, code)
		code, _ = request("GET", "/api/auth/me", nil, legacy)
		require.Equal(t, 401, code)
		_, err = pool.Exec("UPDATE users SET is_active=0 WHERE id=?", recreated)
		require.NoError(t, err)
		code, data = request("DELETE", fmt.Sprintf("/api/admin/organizations/40/admins/%d", recreated), body, st)
		require.Equal(t, 200, code, data)
		agentID, err := database.CreateUser("remove-admin@example.invalid", hash, "Reused Email Agent", "Agent", 40)
		require.NoError(t, err)
		require.NotEqual(t, target, agentID)
		agentLogin := login("remove-admin@example.invalid", 200)
		require.Equal(t, "Agent", agentLogin["user"].(map[string]any)["role"])
		code, _ = request("GET", "/api/auth/me", nil, oldToken)
		require.Equal(t, 401, code)
		code, _ = request("GET", "/api/auth/me", nil, legacy)
		require.Equal(t, 401, code)
	})
	t.Run("parallel deletions retain an active admin", func(t *testing.T) {
		_, err := pool.Exec("INSERT INTO organizations(id,name) VALUES (42,'Parallel Delete Fixture')")
		require.NoError(t, err)
		ids := make([]int64, 2)
		for i := range ids {
			ids[i], err = database.CreateUser(fmt.Sprintf("parallel-delete-%d@example.invalid", i), hash, "Parallel Admin", "Admin", 42)
			require.NoError(t, err)
		}
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, id := range ids {
			go func(id int64) {
				<-start
				results <- database.DeleteTenantAdmin(context.Background(), 42, id, 1, "super@example.invalid")
			}(id)
		}
		close(start)
		success := 0
		for range ids {
			err := <-results
			if err == nil {
				success++
			} else {
				require.ErrorIs(t, err, db.ErrLastActiveTenantAdmin)
			}
		}
		require.Equal(t, 1, success)
		var count int
		require.NoError(t, pool.QueryRow("SELECT COUNT(*) FROM users WHERE org_id=42 AND is_active=1 AND role='Admin'").Scan(&count))
		require.Equal(t, 1, count)
	})
	t.Run("central Tata secrets and campaign fallback enforce access", func(t *testing.T) {
		account, err := database.CreateOrgExotelAccount(0, "tata", "Synthetic Shared Security Account", "private-support-key", "private-token", "", "", "919999000000", "synthetic-agent", "exoml", "outbound", "", "", true)
		require.NoError(t, err)
		require.NoError(t, database.SetTataOrganizationAccounts(context.Background(), 1, 2, []int64{account}, nil))
		result, err := pool.Exec("INSERT INTO campaigns(org_id,name,exotel_account_id) VALUES (2,'Synthetic security campaign',?)", account)
		require.NoError(t, err)
		campaign, err := result.LastInsertId()
		require.NoError(t, err)
		endpoint := fmt.Sprintf("/api/campaigns/%d/exotel-creds", campaign)
		code, data := request("GET", endpoint, nil, at)
		require.Equal(t, 200, code, data)
		require.Empty(t, data["exotel_api_key"])
		require.Empty(t, data["exotel_api_token"])
		require.Equal(t, "919999000000", data["exotel_caller_id"])
		code, data = request("GET", endpoint, nil, st)
		require.Equal(t, 200, code, data)
		require.Equal(t, "private-support-key", data["exotel_api_key"])
		owned, err := database.CreateOrgExotelAccount(2, "tata", "Synthetic Owned Security Account", "owned-private-key", "owned-private-token", "", "", "919999000002", "synthetic-agent", "exoml", "outbound", "", "", false)
		require.NoError(t, err)
		_, err = pool.Exec("UPDATE campaigns SET exotel_account_id=? WHERE id=?", owned, campaign)
		require.NoError(t, err)
		for _, provider := range []string{"tata", "smartflo", "tata_tele"} {
			_, err = pool.Exec("UPDATE org_exotel_accounts SET provider=? WHERE id=?", provider, owned)
			require.NoError(t, err)
			require.NoError(t, database.SetTataSetupLocked(context.Background(), 1, 2, false))
			code, data = request("GET", endpoint, nil, at)
			require.Equal(t, 200, code, data)
			require.Equal(t, "owned-private-key", data["exotel_api_key"])
			require.NoError(t, database.SetTataSetupLocked(context.Background(), 1, 2, true))
			code, data = request("GET", endpoint, nil, at)
			require.Equal(t, 200, code, data)
			require.Empty(t, data["exotel_api_key"])
			require.Empty(t, data["exotel_api_token"])
			code, data = request("GET", endpoint, nil, st)
			require.Equal(t, 200, code, data)
			require.Equal(t, "owned-private-key", data["exotel_api_key"])
		}
		_, err = pool.Exec("UPDATE campaigns SET exotel_account_id=? WHERE id=?", account, campaign)
		require.NoError(t, err)
		agent, err := database.CreateUser("tata-security-agent@example.invalid", hash, "Synthetic Restricted Agent", "Agent", 2)
		require.NoError(t, err)
		// Select an allowed local clock zone; no real carrier is contacted.
		for offset := -12; offset <= 12; offset++ {
			zone := fmt.Sprintf("Etc/GMT%+d", offset)
			if callguard.Check(zone).Allowed {
				_, err = pool.Exec("UPDATE organizations SET timezone=? WHERE id=2", zone)
				require.NoError(t, err)
				break
			}
		}
		_, err = pool.Exec("INSERT INTO org_credits(org_id,balance_paise) VALUES (2,100000) ON DUPLICATE KEY UPDATE balance_paise=100000")
		require.NoError(t, err)
		initiator := dial.New(srv.cfg, nil, database, nil, zap.NewNop())
		for _, explicit := range []int64{0, account} {
			_, err = initiator.Initiate(context.Background(), dial.CallData{CampaignID: campaign, OrgID: 2, UserID: agent, LeadPhone: "919999000001", ExotelAccountID: explicit})
			require.ErrorContains(t, err, "provider account not assigned to this user")
		}
		require.NoError(t, database.SetUserAllowedExotelAccountIDs(agent, 2, []int64{account}))
		_, err = initiator.Initiate(context.Background(), dial.CallData{CampaignID: campaign, OrgID: 2, UserID: agent, LeadPhone: "919999000001"})
		require.ErrorIs(t, err, dial.ErrTataStreamNotReady, "granted account proceeds to readiness guard without contacting carrier")
	})
	// Persist browser-test connection details, with synthetic accounts only.
	if ready := os.Getenv("CALLIFIED_USERNAME_E2E_READY"); ready != "" {
		raw, _ := json.Marshal(map[string]any{"url": httpServer.URL, "password": password, "admin_email": "admin@example.invalid", "super_email": "super@example.invalid", "schema": schema})
		require.NoError(t, os.WriteFile(ready, raw, 0600))
		t.Log("API checks passed; browser harness ready")
		deadline := time.Now().Add(8 * time.Minute)
		for time.Now().Before(deadline) {
			if _, e := os.Stat(ready + ".done"); e == nil {
				return
			}
			time.Sleep(time.Second)
		}
		t.Fatal("browser harness timed out")
	}
}
