package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Lead mirrors the leads table.
type Lead struct {
	ID           int64  `json:"id"`
	OrgID        int64  `json:"org_id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Phone        string `json:"phone"`
	Source       string `json:"source"`
	Status       string `json:"status"`
	FollowUpNote string `json:"follow_up_note"`
	FollowUpAt   string `json:"follow_up_at"`
	Interest     string `json:"interest"`
	Company      string `json:"company"`
	ExternalID   string `json:"external_id"`
	CRMProvider  string `json:"crm_provider"`
	ExecutiveID  int64  `json:"executive_id"`
	CreatedAt    string `json:"created_at"`
}

func scanLead(row interface{ Scan(...any) error }) (*Lead, error) {
	l := &Lead{}
	var orgID, followUpNote, followUpAt, interest, company, extID, crmProvider sql.NullString
	var orgIDInt, executiveID sql.NullInt64
	err := row.Scan(
		&l.ID, &orgIDInt, &l.FirstName, &l.LastName, &l.Phone,
		&l.Source, &l.Status, &followUpNote, &followUpAt, &interest, &company, &extID, &crmProvider,
		&executiveID, &l.CreatedAt,
	)
	_ = orgID
	if err != nil {
		return nil, err
	}
	if orgIDInt.Valid {
		l.OrgID = orgIDInt.Int64
	}
	if executiveID.Valid {
		l.ExecutiveID = executiveID.Int64
	}
	l.FollowUpNote = followUpNote.String
	l.FollowUpAt = followUpAt.String
	l.Interest = interest.String
	l.Company = company.String
	l.ExternalID = extID.String
	l.CRMProvider = crmProvider.String
	return l, nil
}

const leadCols = `id, org_id, first_name, COALESCE(last_name,''), phone,
	COALESCE(source,''), COALESCE(status,'new'), COALESCE(follow_up_note,''),
	COALESCE(follow_up_at,''),
	COALESCE(interest,''), COALESCE(company,''), COALESCE(external_id,''), COALESCE(crm_provider,''),
	COALESCE(executive_id,0),
	DATE_FORMAT(created_at, '%Y-%m-%d %H:%i:%s')`

// leadColsL is leadCols prefixed with table alias "l" for use in JOIN queries.
const leadColsL = `l.id, l.org_id, l.first_name, COALESCE(l.last_name,''), l.phone,
	COALESCE(l.source,''), COALESCE(l.status,'new'), COALESCE(l.follow_up_note,''),
	COALESCE(l.follow_up_at,''),
	COALESCE(l.interest,''), COALESCE(l.company,''), COALESCE(l.external_id,''), COALESCE(l.crm_provider,''),
	COALESCE(l.executive_id,0),
	DATE_FORMAT(l.created_at, '%Y-%m-%d %H:%i:%s')`

func execFilterClause(execIDs []int64, apply bool) (string, []any) {
	return execFilterClauseForAlias("l", execIDs, apply)
}

func execFilterClauseForAlias(alias string, execIDs []int64, apply bool) (string, []any) {
	_ = apply
	if len(execIDs) == 0 {
		return "", nil
	}
	placeholders := make([]string, len(execIDs))
	args := make([]any, len(execIDs))
	for i, id := range execIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	return fmt.Sprintf("COALESCE(%s.executive_id, 0) IN (%s)", alias, strings.Join(placeholders, ",")), args
}

// GetAllLeads returns all leads for the given org (or all orgs if orgID == 0).
// When applyExecFilter is true, only leads whose executive_id is in execIDs
// (including 0 for unassigned leads) are returned.
func (d *DB) GetAllLeads(orgID int64, execIDs []int64, applyExecFilter bool) ([]Lead, error) {
	q := `SELECT ` + leadCols + ` FROM leads l`
	var args []any
	var conds []string
	if orgID != 0 {
		conds = append(conds, `l.org_id = ?`)
		args = append(args, orgID)
	}
	if c, a := execFilterClause(execIDs, applyExecFilter); c != "" {
		conds = append(conds, c)
		args = append(args, a...)
	}
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	q += ` ORDER BY l.created_at DESC`
	return queryLeads(d.pool, q, args...)
}

// GetLeadsPaginated returns one page of leads for the given org ordered by
// created_at DESC, id DESC for stable pagination.
// If excludeCampaignID is set, leads already enrolled in that campaign are omitted.
// When applyExecFilter is true, only leads whose executive_id is in execIDs are returned.
func (d *DB) GetLeadsPaginated(orgID, limit, offset, excludeCampaignID int64, execIDs []int64, applyExecFilter bool) ([]Lead, error) {
	q := `SELECT ` + leadCols + ` FROM leads l`
	var args []any
	var conds []string
	if orgID != 0 {
		conds = append(conds, `l.org_id = ?`)
		args = append(args, orgID)
	}
	if excludeCampaignID != 0 {
		q += ` LEFT JOIN campaign_leads cl ON cl.lead_id = l.id AND cl.campaign_id = ?`
		args = append(args, excludeCampaignID)
		conds = append(conds, `cl.lead_id IS NULL`)
	}
	if c, a := execFilterClause(execIDs, applyExecFilter); c != "" {
		conds = append(conds, c)
		args = append(args, a...)
	}
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	q += ` ORDER BY l.created_at DESC, l.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	return queryLeads(d.pool, q, args...)
}

// CountLeads returns the total number of leads for the given org.
// If excludeCampaignID is set, leads already enrolled in that campaign are omitted.
// When applyExecFilter is true, only leads whose executive_id is in execIDs are counted.
func (d *DB) CountLeads(orgID, excludeCampaignID int64, execIDs []int64, applyExecFilter bool) (int64, error) {
	q := `SELECT COUNT(*) FROM leads l`
	var args []any
	var conds []string
	if orgID != 0 {
		conds = append(conds, `l.org_id = ?`)
		args = append(args, orgID)
	}
	if excludeCampaignID != 0 {
		q += ` LEFT JOIN campaign_leads cl ON cl.lead_id = l.id AND cl.campaign_id = ?`
		args = append(args, excludeCampaignID)
		conds = append(conds, `cl.lead_id IS NULL`)
	}
	if c, a := execFilterClause(execIDs, applyExecFilter); c != "" {
		conds = append(conds, c)
		args = append(args, a...)
	}
	if len(conds) > 0 {
		q += ` WHERE ` + strings.Join(conds, ` AND `)
	}
	var n int64
	err := d.pool.QueryRow(q, args...).Scan(&n)
	return n, err
}

// SearchLeads full-text searches by name/phone/company in the given org.
// If excludeCampaignID is set, leads already enrolled in that campaign are omitted.
// When applyExecFilter is true, only leads whose executive_id is in execIDs are returned.
func (d *DB) SearchLeads(query string, orgID, excludeCampaignID int64, execIDs []int64, applyExecFilter bool) ([]Lead, error) {
	like := "%" + query + "%"
	q := `SELECT ` + leadCols + ` FROM leads l WHERE (l.first_name LIKE ? OR l.last_name LIKE ? OR l.phone LIKE ? OR l.company LIKE ?)`
	args := []any{like, like, like, like}
	if orgID != 0 {
		q += ` AND l.org_id = ?`
		args = append(args, orgID)
	}
	if excludeCampaignID != 0 {
		q += ` AND NOT EXISTS (SELECT 1 FROM campaign_leads cl WHERE cl.lead_id = l.id AND cl.campaign_id = ?)`
		args = append(args, excludeCampaignID)
	}
	if c, a := execFilterClause(execIDs, applyExecFilter); c != "" {
		q += ` AND ` + c
		args = append(args, a...)
	}
	q += ` ORDER BY l.created_at DESC LIMIT 100`
	return queryLeads(d.pool, q, args...)
}

// LeadWithCampaign mirrors a lead row plus the campaign it belongs to.
type LeadWithCampaign struct {
	ID           int64  `json:"id"`
	FirstName    string `json:"first_name"`
	LastName     string `json:"last_name"`
	Phone        string `json:"phone"`
	Company      string `json:"company"`
	Source       string `json:"source"`
	Status       string `json:"status"`
	ExecutiveID  int64  `json:"executive_id"`
	CampaignID   int64  `json:"campaignId"`
	CampaignName string `json:"campaignName"`
}

// SearchLeadsWithCampaigns searches leads by name/phone in the org and returns
// one row per campaign membership. If statuses is provided, only leads whose
// status matches one of the values are returned.
// When applyExecFilter is true, only campaign-lead rows whose executive_id is in execIDs are returned.
func (d *DB) SearchLeadsWithCampaigns(query string, orgID int64, statuses []string, execIDs []int64, applyExecFilter bool) ([]LeadWithCampaign, error) {
	like := "%" + query + "%"
	q := `SELECT l.id, l.first_name, COALESCE(l.last_name,''), l.phone, COALESCE(l.company,''), COALESCE(l.source,''), COALESCE(l.status,'new'), COALESCE(cl.executive_id,0), c.id, c.name
		FROM leads l
		LEFT JOIN campaign_leads cl ON cl.lead_id = l.id
		LEFT JOIN campaigns c ON c.id = cl.campaign_id
		WHERE l.org_id = ? AND (l.first_name LIKE ? OR l.last_name LIKE ? OR l.phone LIKE ? OR l.company LIKE ?)`
	args := []any{orgID, like, like, like, like}
	if len(statuses) > 0 {
		placeholders := make([]string, len(statuses))
		for i := range statuses {
			placeholders[i] = "?"
			args = append(args, statuses[i])
		}
		q += ` AND l.status IN (` + strings.Join(placeholders, ",") + `)`
	}
	if c, a := execFilterClauseForAlias("cl", execIDs, applyExecFilter); c != "" {
		q += ` AND ` + c
		args = append(args, a...)
	}
	q += ` ORDER BY l.created_at DESC LIMIT 100`

	rows, err := d.pool.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LeadWithCampaign
	for rows.Next() {
		var r LeadWithCampaign
		var campaignID sql.NullInt64
		var campaignName sql.NullString
		err := rows.Scan(&r.ID, &r.FirstName, &r.LastName, &r.Phone, &r.Company, &r.Source, &r.Status, &r.ExecutiveID, &campaignID, &campaignName)
		if err != nil {
			return nil, err
		}
		if campaignID.Valid {
			r.CampaignID = campaignID.Int64
		}
		if campaignName.Valid {
			r.CampaignName = campaignName.String
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetLeadByID fetches one lead. Returns nil when not found.
func (d *DB) GetLeadByID(id int64) (*Lead, error) {
	row := d.pool.QueryRow(`SELECT `+leadCols+` FROM leads WHERE id = ?`, id)
	l, err := scanLead(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

// GetLeadByPhone fetches one lead by phone number. Returns nil when not found.
// Used by the live-feed label fallback when the carrier's call_sid didn't
// match a Redis pending entry but the start event still exposes the phone.
func (d *DB) GetLeadByPhone(phone string) (*Lead, error) {
	row := d.pool.QueryRow(`SELECT `+leadCols+` FROM leads WHERE phone = ? LIMIT 1`, phone)
	l, err := scanLead(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

// GetLeadByPhoneOrg fetches one lead by phone within a single org. The plain
// GetLeadByPhone is fine as an internal lookup (used by leadLabel for any
// lead in any org), but anything driven by an authenticated user MUST scope
// to their org_id — otherwise a non-Admin agent could enumerate other tenants'
// leads by phone. orgID == 0 falls back to global match for backward compat
// (legacy single-tenant deployments where leads.org_id is NULL).
// When applyExecFilter is true, only leads whose executive_id is in execIDs are returned.
func (d *DB) GetLeadByPhoneOrg(phone string, orgID int64, execIDs []int64, applyExecFilter bool) (*Lead, error) {
	q := `SELECT ` + leadCols + ` FROM leads l WHERE l.phone = ?`
	args := []any{phone}
	if orgID > 0 {
		q += ` AND (l.org_id = ? OR l.org_id IS NULL)`
		args = append(args, orgID)
	}
	if c, a := execFilterClause(execIDs, applyExecFilter); c != "" {
		q += ` AND ` + c
		args = append(args, a...)
	}
	q += ` LIMIT 1`
	row := d.pool.QueryRow(q, args...)
	l, err := scanLead(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

// GetLeadIDsByPhones returns a map phone->lead_id for all leads in the given
// org matching the provided phone numbers. Useful for bulk CSV import so we
// don't query once per row.
func (d *DB) GetLeadIDsByPhones(orgID int64, phones []string) (map[string]int64, error) {
	out := make(map[string]int64)
	if len(phones) == 0 {
		return out, nil
	}
	const chunk = 5000
	for i := 0; i < len(phones); i += chunk {
		end := i + chunk
		if end > len(phones) {
			end = len(phones)
		}
		args := make([]any, 0, end-i+1)
		args = append(args, orgID)
		placeholders := make([]string, 0, end-i)
		for _, p := range phones[i:end] {
			args = append(args, p)
			placeholders = append(placeholders, "?")
		}
		q := `SELECT phone, id FROM leads WHERE org_id=? AND phone IN (` + strings.Join(placeholders, ",") + `)`
		rows, err := d.pool.Query(q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var phone string
			var id int64
			if err := rows.Scan(&phone, &id); err != nil {
				rows.Close()
				return nil, err
			}
			out[phone] = id
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

// CreateLead inserts a new lead. Returns the new ID.
func (d *DB) CreateLead(firstName, lastName, phone, source, interest, company string, executiveID, orgID int64) (int64, error) {
	res, err := d.pool.Exec(
		`INSERT INTO leads (org_id, first_name, last_name, phone, source, interest, company, executive_id)
		 VALUES (?,?,?,?,?,?,?,?)`,
		nullInt64(orgID), firstName, lastName, phone, source, nullString(interest), company, nullInt64(executiveID),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateLead updates mutable fields and reports whether the scoped lead exists.
func (d *DB) UpdateLead(id int64, firstName, lastName, phone, source, interest, company string, executiveID, orgID int64) (bool, error) {
	res, err := d.pool.Exec(
		`UPDATE leads SET first_name=?, last_name=?, phone=?, source=?, interest=?, company=?, executive_id=?
		 WHERE id=? AND org_id=?`,
		firstName, lastName, phone, source, nullString(interest), company, nullInt64(executiveID), id, orgID,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	// MySQL reports zero changed rows when all submitted values are unchanged.
	var exists bool
	err = d.pool.QueryRow(`SELECT EXISTS (SELECT 1 FROM leads WHERE id=? AND org_id=?)`, id, orgID).Scan(&exists)
	return exists, err
}

// DeleteLead deletes a lead scoped to the given org and removes it from all
// campaigns it is enrolled in. Returns true if deleted.
func (d *DB) DeleteLead(id, orgID int64) (bool, error) {
	tx, err := d.pool.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM campaign_leads WHERE lead_id=?`, id); err != nil {
		return false, err
	}

	res, err := tx.Exec(
		`DELETE FROM leads WHERE id=? AND (org_id=? OR org_id IS NULL)`, id, orgID)
	if err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateLeadName updates only the first/last name of a lead.
// Used by CSV import to refresh names for leads matched by phone number.
func (d *DB) UpdateLeadName(id int64, firstName, lastName string) error {
	_, err := d.pool.Exec(
		`UPDATE leads SET first_name=?, last_name=? WHERE id=?`,
		firstName, lastName, id)
	return err
}

// UpdateLeadStatus sets the status column.
func (d *DB) UpdateLeadStatus(id int64, status string) error {
	_, err := d.pool.Exec(`UPDATE leads SET status=? WHERE id=?`, status, id)
	return err
}

// UpdateLeadSource sets only the source column, scoped to org.
func (d *DB) UpdateLeadSource(id int64, source string, orgID int64) (bool, error) {
	res, err := d.pool.Exec(
		`UPDATE leads SET source=? WHERE id=? AND (org_id=? OR org_id IS NULL)`,
		nullString(source), id, orgID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateLeadNote sets the follow_up_note column.
func (d *DB) UpdateLeadNote(id int64, note string) error {
	_, err := d.pool.Exec(`UPDATE leads SET follow_up_note=? WHERE id=?`, note, id)
	return err
}

// UpdateLeadDisposition atomically updates the disposition fields saved after a
// call: status, follow-up note, and follow-up datetime. followUpAt may be empty
// to clear the follow-up datetime.
func (d *DB) UpdateLeadDisposition(id int64, status, note, followUpAt string) error {
	var fuAt interface{}
	if strings.TrimSpace(followUpAt) == "" {
		fuAt = nil
	} else {
		fuAt = followUpAt
	}
	_, err := d.pool.Exec(
		`UPDATE leads SET status=?, follow_up_note=?, follow_up_at=? WHERE id=?`,
		status, note, fuAt, id)
	return err
}

// BulkCreateLeads inserts multiple leads, skipping duplicates. Returns (imported, errors).
// Errors use the Row field from each LeadImportRow, so callers can map them back to the
// original CSV line number.
func (d *DB) BulkCreateLeads(rows []LeadImportRow, orgID int64) (int, []string) {
	if len(rows) == 0 {
		return 0, nil
	}

	const batchSize = 1000
	var imported int
	var errs []string

	for i := 0; i < len(rows); i += batchSize {
		end := i + batchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[i:end]

		placeholders := strings.Repeat("(?,?,?,?,?,?,?,?),", len(batch)-1) + "(?,?,?,?,?,?,?,?)"
		q := `INSERT INTO leads (org_id, first_name, last_name, phone, source, interest, company, executive_id) VALUES ` + placeholders
		args := make([]any, 0, len(batch)*8)
		for _, r := range batch {
			args = append(args, nullInt64(orgID), r.FirstName, r.LastName, r.Phone, r.Source, nullString(""), r.Company, nullInt64(0))
		}

		res, err := d.pool.Exec(q, args...)
		if err != nil {
			// Fallback: insert row-by-row so we can report which rows failed.
			for _, r := range batch {
				_, err := d.CreateLead(r.FirstName, r.LastName, r.Phone, r.Source, "", r.Company, 0, orgID)
				if err != nil {
					msg := err.Error()
					if strings.Contains(msg, "Duplicate") || strings.Contains(msg, "1062") {
						msg = "duplicate phone"
					}
					rowNum := r.Row
					if rowNum <= 0 {
						rowNum = 1
					}
					errs = append(errs, fmt.Sprintf("Row %d: %s", rowNum, msg[:min(len(msg), 50)]))
				} else {
					imported++
				}
			}
			continue
		}
		n, _ := res.RowsAffected()
		imported += int(n)
	}
	return imported, errs
}

// LeadImportRow holds one CSV row for bulk import.
type LeadImportRow struct {
	Row       int // original 1-based CSV row number (header is row 1)
	FirstName string
	LastName  string
	Phone     string
	Source    string
	Company   string
}

// Document mirrors the documents table.
type Document struct {
	ID         int64  `json:"id"`
	LeadID     int64  `json:"lead_id"`
	FileName   string `json:"file_name"`
	FileURL    string `json:"file_url"`
	UploadedAt string `json:"uploaded_at"`
}

// GetDocumentsByLead returns all documents for a lead.
func (d *DB) GetDocumentsByLead(leadID int64) ([]Document, error) {
	rows, err := d.pool.Query(
		`SELECT id, lead_id, file_name, file_url, DATE_FORMAT(uploaded_at,'%Y-%m-%d %H:%i:%s')
		 FROM documents WHERE lead_id=? ORDER BY uploaded_at DESC`, leadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var docs []Document
	for rows.Next() {
		var doc Document
		if err := rows.Scan(&doc.ID, &doc.LeadID, &doc.FileName, &doc.FileURL, &doc.UploadedAt); err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	return docs, rows.Err()
}

// CreateDocument inserts a document record.
func (d *DB) CreateDocument(leadID int64, fileName, fileURL string) error {
	_, err := d.pool.Exec(
		`INSERT INTO documents (lead_id, file_name, file_url) VALUES (?,?,?)`,
		leadID, fileName, fileURL)
	return err
}

// Transcript mirrors call_transcripts.
//
// Transcript is the MySQL JSON column — we use json.RawMessage so it passes
// through encoding/json unmolested (as a real JSON array), instead of being
// re-encoded as a JSON string. The frontend's TranscriptModal does
// `Array.isArray(t.transcript)` and iterates directly, so the API must send
// an array, not an escaped string. Python's MySQL driver decodes JSON natively
// (returns list[dict]), and FastAPI serialises it the same way — this matches
// that behavior so the modal renders transcript bubbles.
type Transcript struct {
	ID            int64           `json:"id"`
	LeadID        int64           `json:"lead_id"`
	CampaignID    int64           `json:"campaign_id"`
	OrgID         int64           `json:"org_id"`
	CallSid       string          `json:"call_sid"`
	Transcript    json.RawMessage `json:"transcript"`
	RecordingURL  string          `json:"recording_url"`
	TTSLanguage   string          `json:"tts_language"`
	CallDurationS float64         `json:"call_duration_s"`
	CreatedAt     string          `json:"created_at"`
}

// InboundReceptionistCall is a CRM-friendly row for leadless inbound web-sim
// calls after post-call extraction has created or matched a lead.
type InboundReceptionistCall struct {
	HandlingMode     string          `json:"handling_mode"`
	ForwardedName    string          `json:"forwarded_name"`
	ForwardedPhone   string          `json:"forwarded_phone"`
	ForwardedOutcome string          `json:"forwarded_outcome,omitempty"`
	CallLogID        int64           `json:"call_log_id"`
	TranscriptID     int64           `json:"transcript_id"`
	LeadID           int64           `json:"lead_id"`
	FirstName        string          `json:"first_name"`
	LastName         string          `json:"last_name"`
	Phone            string          `json:"phone"`
	Interest         string          `json:"interest"`
	Status           string          `json:"status"`
	Transcript       json.RawMessage `json:"transcript"`
	RecordingURL     string          `json:"recording_url"`
	CallDurationS    float64         `json:"call_duration_s"`
	CreatedAt        string          `json:"created_at"`
}

// EnsureCallTranscriptColumns adds metadata needed for newer call surfaces.
func (d *DB) EnsureCallTranscriptColumns() error {
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN direction VARCHAR(20) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN inbound_first_name VARCHAR(255) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN inbound_last_name VARCHAR(255) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN inbound_phone VARCHAR(50) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN inbound_interest VARCHAR(255) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN inbound_status VARCHAR(50) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN status VARCHAR(50) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD COLUMN call_sid VARCHAR(255) DEFAULT NULL`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD INDEX idx_ct_direction_org_created (direction, org_id, created_at)`)
	_, _ = d.pool.Exec(`ALTER TABLE call_transcripts ADD INDEX idx_ct_call_sid (call_sid)`)
	return nil
}

// GetTranscriptsByLead returns all transcripts for a lead.
func (d *DB) GetTranscriptsByLead(leadID int64) ([]Transcript, error) {
	rows, err := d.pool.Query(
		`SELECT id, COALESCE(lead_id,0), COALESCE(campaign_id,0), COALESCE(org_id,0),
		        COALESCE(call_sid,''), COALESCE(transcript,'[]'), COALESCE(recording_url,''),
		        COALESCE(tts_language,''),
		        COALESCE(call_duration_s,0),
		        DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		 FROM call_transcripts WHERE lead_id=? ORDER BY created_at DESC`, leadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Transcript
	for rows.Next() {
		var t Transcript
		if err := rows.Scan(&t.ID, &t.LeadID, &t.CampaignID, &t.OrgID, &t.CallSid, &t.Transcript, &t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// GetRecentTranscriptForRecordingAttach returns the freshest transcript row
// created after since for a lead/campaign. Browser/web-sim uploads use this so
// an older carrier recording for the same lead cannot block the new recording.
func (d *DB) GetRecentTranscriptForRecordingAttach(leadID, campaignID int64, since time.Time) (*Transcript, error) {
	args := []any{leadID, since}
	q := `SELECT id, COALESCE(lead_id,0), COALESCE(campaign_id,0), COALESCE(org_id,0),
		       COALESCE(transcript,'[]'), COALESCE(recording_url,''),
		       COALESCE(tts_language,''), COALESCE(call_duration_s,0),
		       DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts
		WHERE lead_id=? AND created_at >= ?`
	if campaignID > 0 {
		q += ` AND campaign_id=?`
		args = append(args, campaignID)
	}
	q += ` ORDER BY created_at DESC LIMIT 1`

	row := d.pool.QueryRow(q, args...)
	var t Transcript
	if err := row.Scan(&t.ID, &t.LeadID, &t.CampaignID, &t.OrgID, &t.Transcript, &t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &t, nil
}

// GetRecentCallTimeline returns the most recent call transcripts for an org (across all leads).
func (d *DB) GetRecentCallTimeline(orgID int64, limit int) ([]Transcript, error) {
	rows, err := d.pool.Query(`
		SELECT ct.id, COALESCE(ct.lead_id,0), COALESCE(ct.campaign_id,0), COALESCE(ct.org_id,0),
		COALESCE(ct.transcript,'[]'), COALESCE(ct.recording_url,''),
		COALESCE(ct.tts_language,''),
		COALESCE(ct.call_duration_s,0),
		DATE_FORMAT(ct.created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts ct
		JOIN leads l ON ct.lead_id=l.id
		WHERE l.org_id=?
		ORDER BY ct.created_at DESC LIMIT ?`, orgID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Transcript
	for rows.Next() {
		var t Transcript
		if err := rows.Scan(&t.ID, &t.LeadID, &t.CampaignID, &t.OrgID, &t.Transcript,
			&t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// GetRecentInboundReceptionistCalls returns recent inbound receptionist calls
// after they have been attached to CRM leads.
func (d *DB) GetRecentInboundReceptionistCalls(orgID int64, limit int) ([]InboundReceptionistCall, error) {
	rows, err := d.pool.Query(`
		SELECT ct.id, COALESCE(l.id,0),
		       COALESCE(l.first_name, ''),
		       COALESCE(l.last_name, ''),
		       COALESCE(CONVERT(ct.inbound_phone USING utf8mb4) COLLATE utf8mb4_unicode_ci, CONVERT(l.phone USING utf8mb4) COLLATE utf8mb4_unicode_ci, ''),
		       COALESCE(CONVERT(ct.inbound_interest USING utf8mb4) COLLATE utf8mb4_unicode_ci, CONVERT(l.interest USING utf8mb4) COLLATE utf8mb4_unicode_ci, ''),
		       COALESCE(CONVERT(ct.inbound_status USING utf8mb4) COLLATE utf8mb4_unicode_ci, CONVERT(l.status USING utf8mb4) COLLATE utf8mb4_unicode_ci, 'new'),
		       COALESCE(ct.transcript,'[]'), COALESCE(ct.recording_url,''),
		       COALESCE(ct.call_duration_s,0),
		       DATE_FORMAT(ct.created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts ct
		LEFT JOIN leads l ON l.id=(
 SELECT matched.id FROM leads matched
 WHERE matched.org_id=ct.org_id AND (
 matched.id=ct.lead_id OR (
 COALESCE(ct.inbound_phone,'')<>'' AND
 BINARY REPLACE(REPLACE(REPLACE(matched.phone,'+',''),' ',''),'-','') IN (
 BINARY REPLACE(REPLACE(REPLACE(ct.inbound_phone,'+',''),' ',''),'-',''),
 BINARY CONCAT('91',REPLACE(REPLACE(REPLACE(ct.inbound_phone,'+',''),' ',''),'-','')),
 BINARY IF(LEFT(REPLACE(ct.inbound_phone,'+',''),2)='91' AND LENGTH(REPLACE(ct.inbound_phone,'+',''))=12,SUBSTRING(REPLACE(ct.inbound_phone,'+',''),3),'')
 ))) ORDER BY (matched.id=ct.lead_id) DESC,matched.id LIMIT 1
 )
		WHERE ct.org_id=? AND (ct.direction='inbound' OR l.source='Inbound Call')
		ORDER BY ct.created_at DESC
		LIMIT ?`, orgID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []InboundReceptionistCall
	for rows.Next() {
		var c InboundReceptionistCall
		c.HandlingMode = "ai"
		if err := rows.Scan(&c.TranscriptID, &c.LeadID, &c.FirstName, &c.LastName, &c.Phone,
			&c.Interest, &c.Status, &c.Transcript, &c.RecordingURL, &c.CallDurationS, &c.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// SaveCallTranscript inserts a call transcript row and returns the new ID.
// transcriptJSON should be a JSON array of {role,text} objects.
// ttsLanguage is the BCP-47-ish language code the call was conducted in
// (hi, mr, bn, gu, pa, ta, te, kn, ml, en); empty string stores NULL.
//
// orgID is the owning org. If the caller passes 0 we fall back to the lead's
// org — this matters because web-sim calls don't hit the Redis hydration path
// that populates sess.OrgID, so without the fallback every web-sim row would
// land with org_id=NULL and get filtered out of the Analytics dashboard.
func (d *DB) SaveCallTranscript(leadID, campaignID, orgID int64, transcriptJSON, recordingURL, ttsLanguage string, durationS float32) (int64, error) {
	return d.SaveCallTranscriptWithCallSid(leadID, campaignID, orgID, "", transcriptJSON, recordingURL, ttsLanguage, durationS)
}

// SaveCallTranscriptWithCallSid inserts a call transcript and stores the exact
// call/stream SID so async browser recording uploads attach to the right row.
func (d *DB) SaveCallTranscriptWithCallSid(leadID, campaignID, orgID int64, callSid, transcriptJSON, recordingURL, ttsLanguage string, durationS float32) (int64, error) {
	if orgID == 0 && leadID > 0 {
		_ = d.pool.QueryRow(`SELECT org_id FROM leads WHERE id=?`, leadID).Scan(&orgID)
	}
	res, err := d.pool.Exec(
		`INSERT INTO call_transcripts (lead_id, campaign_id, org_id, call_sid, transcript, recording_url, tts_language, call_duration_s)
		 VALUES (?,?,?,?,?,?,?,?)`,
		nullInt64(leadID), nullInt64(campaignID), nullInt64(orgID),
		nullString(callSid), transcriptJSON, nullString(recordingURL), nullString(ttsLanguage), durationS)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetTranscriptByCallSid fetches the newest transcript row for one exact call SID.
func (d *DB) GetTranscriptByCallSid(callSid string) (*Transcript, error) {
	row := d.pool.QueryRow(`
		SELECT id, COALESCE(lead_id,0), COALESCE(campaign_id,0), COALESCE(org_id,0),
		       COALESCE(call_sid,''), COALESCE(transcript,'[]'), COALESCE(recording_url,''),
		       COALESCE(tts_language,''), COALESCE(call_duration_s,0),
		       DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts WHERE call_sid=? ORDER BY id DESC LIMIT 1`, callSid)
	var t Transcript
	if err := row.Scan(&t.ID, &t.LeadID, &t.CampaignID, &t.OrgID, &t.CallSid, &t.Transcript, &t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &t, nil
}

// GetTranscriptByID fetches a single transcript by its primary key.
// Returns (nil, nil) when no row matches.
func (d *DB) GetTranscriptByID(id int64) (*Transcript, error) {
	row := d.pool.QueryRow(`
		SELECT id, COALESCE(lead_id,0), COALESCE(campaign_id,0), COALESCE(org_id,0),
		       COALESCE(call_sid,''), COALESCE(transcript,'[]'), COALESCE(recording_url,''),
		       COALESCE(tts_language,''),
		       COALESCE(call_duration_s,0),
		       DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts WHERE id=?`, id)
	var t Transcript
	err := row.Scan(&t.ID, &t.LeadID, &t.CampaignID, &t.OrgID, &t.CallSid, &t.Transcript, &t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// GetTranscriptByRecordingURL returns the transcript whose recording_url matches
// the given value and whose org_id matches the caller. Used to authorise access
// to local recording files served by /api/recordings/{filename}.
// Also checks call_logs as a fallback because some recordings are saved there
// before the transcript row is updated.
func (d *DB) GetTranscriptByRecordingURL(orgID int64, recordingURL string) (*Transcript, error) {
	row := d.pool.QueryRow(`
		SELECT id, COALESCE(lead_id,0), COALESCE(campaign_id,0), COALESCE(org_id,0),
		       COALESCE(transcript,'[]'), COALESCE(recording_url,''),
		       COALESCE(tts_language,''),
		       COALESCE(call_duration_s,0),
		       DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts
		WHERE org_id=? AND recording_url=?`, orgID, recordingURL)
	var t Transcript
	err := row.Scan(&t.ID, &t.LeadID, &t.CampaignID, &t.OrgID, &t.Transcript, &t.RecordingURL, &t.TTSLanguage, &t.CallDurationS, &t.CreatedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		return &t, nil
	}

	// Fallback: recordings are sometimes stored in call_logs.recording_url
	// while call_transcripts.recording_url remains NULL.
	row = d.pool.QueryRow(`
		SELECT cl.id, COALESCE(cl.lead_id,0), COALESCE(cl.campaign_id,0), COALESCE(cl.org_id,0),
		       '[]', COALESCE(cl.recording_url,''),
		       '',
		       0,
		       DATE_FORMAT(cl.created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_logs cl
		WHERE cl.org_id=? AND cl.recording_url=?`, orgID, recordingURL)
	var ct Transcript
	err = row.Scan(&ct.ID, &ct.LeadID, &ct.CampaignID, &ct.OrgID, &ct.Transcript, &ct.RecordingURL, &ct.TTSLanguage, &ct.CallDurationS, &ct.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return d.getWebSimTranscriptByRecordingURL(orgID, recordingURL)
	}
	return &ct, err
}

// UpdateCallTranscriptRecording updates the recording URL on an existing transcript.
func (d *DB) UpdateCallTranscriptRecording(transcriptID int64, recordingURL string) error {
	_, err := d.pool.Exec(`UPDATE call_transcripts SET recording_url=? WHERE id=?`, recordingURL, transcriptID)
	return err
}

// UpdateCallTranscriptContents fills in transcript, duration and language on an
// existing row. Used when the browser upload created an empty placeholder row
// before finalizeCall had a chance to populate it.
func (d *DB) UpdateCallTranscriptContents(transcriptID int64, transcriptJSON string, durationS float32, ttsLanguage string) error {
	_, err := d.pool.Exec(`
		UPDATE call_transcripts
		SET transcript=?, call_duration_s=?, tts_language=?, status='completed'
		WHERE id=?`,
		transcriptJSON, durationS, nullString(ttsLanguage), transcriptID)
	return err
}

// UpdateCallTranscriptText applies an audio-verified transcript without
// changing the recording URL, duration, or other call metadata.
func (d *DB) UpdateCallTranscriptText(transcriptID int64, transcriptJSON string) error {
	_, err := d.pool.Exec(`UPDATE call_transcripts SET transcript=? WHERE id=?`, transcriptJSON, transcriptID)
	return err
}

// UpdateCallTranscriptLead attaches a previously leadless inbound transcript to
// the lead created or matched during post-call extraction.
func (d *DB) UpdateCallTranscriptLead(transcriptID, leadID int64) error {
	_, err := d.pool.Exec(`UPDATE call_transcripts SET lead_id=? WHERE id=?`, leadID, transcriptID)
	return err
}

// UpdateCallTranscriptDirection marks a transcript as inbound/outbound for
// call-specific views that should not depend on lead metadata.
func (d *DB) UpdateCallTranscriptDirection(transcriptID int64, direction string) error {
	_, err := d.pool.Exec(`UPDATE call_transcripts SET direction=? WHERE id=?`, nullString(direction), transcriptID)
	return err
}

// UpdateCallTranscriptInboundDetails stores editable per-call customer details
// directly on the transcript row.
func (d *DB) UpdateCallTranscriptInboundDetails(transcriptID int64, firstName, lastName, phone, interest, status string) error {
	_, err := d.pool.Exec(`
		UPDATE call_transcripts
		SET inbound_first_name=?, inbound_last_name=?, inbound_phone=?, inbound_interest=?, inbound_status=?
		WHERE id=?`,
		nullString(firstName), nullString(lastName), nullString(phone), nullString(interest), nullString(status), transcriptID)
	return err
}

// GetReceptionistCallByTranscript fetches one inbound receptionist call row.
func (d *DB) GetReceptionistCallByTranscript(orgID, transcriptID int64) (*InboundReceptionistCall, error) {
	row := d.pool.QueryRow(`
		SELECT ct.id, COALESCE(l.id,0),
		       COALESCE(l.first_name, ''),
		       COALESCE(l.last_name, ''),
		       COALESCE(ct.inbound_phone, l.phone, ''),
		       COALESCE(ct.inbound_interest, l.interest, ''),
		       COALESCE(ct.inbound_status, l.status, 'new'),
		       COALESCE(ct.transcript,'[]'), COALESCE(ct.recording_url,''),
		       COALESCE(ct.call_duration_s,0),
		       DATE_FORMAT(ct.created_at,'%Y-%m-%d %H:%i:%s')
		FROM call_transcripts ct
		LEFT JOIN leads l ON l.id=(
 SELECT matched.id FROM leads matched
 WHERE matched.org_id=ct.org_id AND (
 matched.id=ct.lead_id OR (
 COALESCE(ct.inbound_phone,'')<>'' AND
 REPLACE(REPLACE(REPLACE(matched.phone,'+',''),' ',''),'-','') IN (
 REPLACE(REPLACE(REPLACE(ct.inbound_phone,'+',''),' ',''),'-',''),
 CONCAT('91',REPLACE(REPLACE(REPLACE(ct.inbound_phone,'+',''),' ',''),'-','')),
 IF(LEFT(REPLACE(ct.inbound_phone,'+',''),2)='91' AND LENGTH(REPLACE(ct.inbound_phone,'+',''))=12,SUBSTRING(REPLACE(ct.inbound_phone,'+',''),3),'')
 ))) ORDER BY (matched.id=ct.lead_id) DESC,matched.id LIMIT 1
 )
		WHERE ct.org_id=? AND ct.id=? AND (ct.direction='inbound' OR l.source='Inbound Call')
		LIMIT 1`, orgID, transcriptID)
	var c InboundReceptionistCall
	c.HandlingMode = "ai"
	if err := row.Scan(&c.TranscriptID, &c.LeadID, &c.FirstName, &c.LastName, &c.Phone,
		&c.Interest, &c.Status, &c.Transcript, &c.RecordingURL, &c.CallDurationS, &c.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

// UpdateHumanCallTranscriptRecording finds the human-call transcript stub
// (identified by the "Human call" system message) for a given lead+campaign and
// sets its recording_url. Falls back to a call_sid match in call_logs if the
// transcript can be correlated.
func (d *DB) UpdateHumanCallTranscriptRecording(leadID, campaignID int64, callSid, recordingURL string) error {
	// Find the most recent transcript stub for this lead+campaign that has no recording yet.
	var transcriptID int64
	err := d.pool.QueryRow(`
		SELECT id FROM call_transcripts
		WHERE lead_id=? AND campaign_id=? AND recording_url IS NULL
		  AND transcript LIKE '%Human call%'
		ORDER BY created_at DESC LIMIT 1`, leadID, campaignID).Scan(&transcriptID)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(`UPDATE call_transcripts SET recording_url=? WHERE id=?`, recordingURL, transcriptID)
	return err
}

// UpdateHumanCallTranscriptDuration updates call_duration_s for the most recent
// human-call stub for a given lead+campaign (matched by call_sid via call_logs).
func (d *DB) UpdateHumanCallTranscriptDuration(callSid string, durationS float64) error {
	_, err := d.pool.Exec(`
		UPDATE call_transcripts ct
		JOIN call_logs cl ON cl.lead_id=ct.lead_id AND cl.campaign_id=ct.campaign_id
		SET ct.call_duration_s=?
		WHERE cl.call_sid=? AND ct.transcript LIKE '%Human call%'
		  AND ct.call_duration_s=0
		ORDER BY ct.created_at DESC
		LIMIT 1`, durationS, callSid)
	return err
}

// CountLeadsByOrgAndIDs returns how many of the supplied lead IDs belong to
// the given org. Used to validate bulk campaign-enrolment requests.
func (d *DB) CountLeadsByOrgAndIDs(orgID int64, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(ids))
	args := []any{orgID}
	for i, id := range ids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	q := fmt.Sprintf("SELECT COUNT(*) FROM leads WHERE org_id=? AND id IN (%s)", strings.Join(placeholders, ","))
	var n int64
	err := d.pool.QueryRow(q, args...).Scan(&n)
	return n, err
}

// helpers

func queryLeads(pool *sql.DB, q string, args ...any) ([]Lead, error) {
	rows, err := pool.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var leads []Lead
	for rows.Next() {
		l, err := scanLead(rows)
		if err != nil {
			return nil, err
		}
		leads = append(leads, *l)
	}
	return leads, rows.Err()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ensure time import is used
var _ = time.Now
