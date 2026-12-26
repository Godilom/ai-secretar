package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type calendarReconciliationRecord struct {
	ID               int64  `json:"id"`
	MessageID        int64  `json:"message_id,omitempty"`
	OperationID      int64  `json:"operation_id,omitempty"`
	CalendarEventID  string `json:"calendar_event_id,omitempty"`
	Operation        string `json:"operation"`
	Decision         string `json:"decision"`
	VerifiedViaMCP   bool   `json:"verified_via_mcp"`
	PreviousStatus   string `json:"previous_status"`
	ResolvedStatus   string `json:"resolved_status"`
	ExpectedRevision int64  `json:"expected_revision"`
	Note             string `json:"note,omitempty"`
	CreatedAt        string `json:"created_at"`
}

type calendarUnknownOperation struct {
	ID               int64  `json:"id"`
	OperationKey     string `json:"operation_key"`
	Operation        string `json:"operation"`
	EventID          string `json:"event_id,omitempty"`
	Title            string `json:"title,omitempty"`
	StartRFC3339     string `json:"start_rfc3339,omitempty"`
	EndRFC3339       string `json:"end_rfc3339,omitempty"`
	Timezone         string `json:"timezone,omitempty"`
	Status           string `json:"status"`
	ResolvedDecision string `json:"resolved_decision,omitempty"`
	LastErrorCode    string `json:"last_error_code,omitempty"`
	Revision         int64  `json:"revision"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

type archivedDeadJob struct {
	ID          int64  `json:"id"`
	AccountID   int64  `json:"account_id,omitempty"`
	MessageID   int64  `json:"message_id,omitempty"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	MaxAttempts int    `json:"max_attempts"`
	ErrorCode   string `json:"error_code,omitempty"`
	CreatedAtMs int64  `json:"created_at_ms"`
	FinishedAt  int64  `json:"finished_at_ms"`
	ArchivedAt  string `json:"archived_at"`
}

// recordUnknownCalendarOpTx records a standalone calendar_create/update/delete whose outcome
// became uncertain so the owner can inspect, verify against Calendar MCP, and reconcile it.
func recordUnknownCalendarOpTx(ctx context.Context, tx *sql.Tx, j durableJob, code string) error {
	var p queuedCalendar
	_ = json.Unmarshal([]byte(j.Payload), &p)
	op := strings.TrimPrefix(j.Kind, "calendar_")
	eventID := p.ID
	title := p.Create.Title
	start := p.Create.Start
	end := p.Create.End
	tz := p.Create.Timezone
	if tz == "" {
		tz = p.Timezone
	}
	if op == "update" {
		if p.Update.Title != nil {
			title = *p.Update.Title
		}
		if p.Update.Start != nil {
			start = *p.Update.Start
		}
		if p.Update.End != nil {
			end = *p.Update.End
		}
	}
	opKey := j.Key
	_, err := tx.ExecContext(ctx, `INSERT INTO calendar_operations(
		owner_id, operation_key, operation, event_id, title, start_rfc3339, end_rfc3339, timezone, status, last_error_code, updated_at)
		VALUES(?,?,?,?,?,?,?,?,'unknown',?,unixepoch())
		ON CONFLICT(owner_id, operation_key) DO UPDATE SET
			status='unknown', last_error_code=excluded.last_error_code, updated_at=unixepoch(),revision=calendar_operations.revision+1,resolved_decision=''`,
		j.OwnerID, opKey, op, eventID, title, start, end, tz, code)
	return err
}

func listCalendarReconciliations(ctx context.Context, ownerID, messageID int64) ([]calendarReconciliationRecord, error) {
	q := `SELECT id, coalesce(message_id,0), coalesce(operation_id,0), calendar_event_id, operation, decision,
		verified_via_mcp, previous_status, resolved_status, expected_revision, note, created_at
		FROM calendar_reconciliations WHERE owner_id=?`
	args := []any{ownerID}
	if messageID > 0 {
		q += ` AND message_id=?`
		args = append(args, messageID)
	}
	q += ` ORDER BY id DESC LIMIT 50`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []calendarReconciliationRecord{}
	for rows.Next() {
		var r calendarReconciliationRecord
		var verifiedInt int
		var createdUnix int64
		if err = rows.Scan(&r.ID, &r.MessageID, &r.OperationID, &r.CalendarEventID, &r.Operation, &r.Decision,
			&verifiedInt, &r.PreviousStatus, &r.ResolvedStatus, &r.ExpectedRevision, &r.Note, &createdUnix); err != nil {
			return nil, err
		}
		r.VerifiedViaMCP = verifiedInt != 0
		r.CreatedAt = formatUnixOptional(createdUnix)
		out = append(out, r)
	}
	return out, rows.Err()
}

// GET /api/emails/{id}/calendar/reconcile
func (api *mailAPI) getMessageCalendarReconcile(w http.ResponseWriter, r *http.Request, store mailStore, message scopedMessage) {
	var linkStatus, idemKey, title, startRFC, endRFC, tz, lastErr, calEventID string
	err := db.QueryRowContext(r.Context(), `SELECT status, idempotency_key, title, start_rfc3339, end_rfc3339, timezone, last_error_code, calendar_event_id
		FROM message_calendar_links WHERE owner_id=? AND message_id=?`, store.ownerID, message.ID).
		Scan(&linkStatus, &idemKey, &title, &startRFC, &endRFC, &tz, &lastErr, &calEventID)
	if errors.Is(err, sql.ErrNoRows) {
		linkStatus = message.CalendarStatus
	} else if err != nil {
		writeActionError(w, err)
		return
	}
	history, err := listCalendarReconciliations(r.Context(), store.ownerID, message.ID)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"message_id":        message.ID,
		"revision":          message.Revision,
		"calendar_status":   message.CalendarStatus,
		"calendar_event_id": message.CalendarEventID,
		"link": map[string]any{
			"status":            linkStatus,
			"idempotency_key":   idemKey,
			"source_ref":        fmt.Sprintf("message:%d", message.ID),
			"title":             title,
			"start_rfc3339":     startRFC,
			"end_rfc3339":       endRFC,
			"timezone":          tz,
			"last_error_code":   lastErr,
			"calendar_event_id": calEventID,
		},
		"history": history,
	})
}

func (api *mailAPI) findMessageEventInCalendar(ctx context.Context, caller calendarCaller, message scopedMessage, title string) (*calendarEvent, error) {
	svc := api.calendarService()
	if svc == nil {
		return nil, ErrNotConfigured{"сервис календаря"}
	}
	sourceRef := fmt.Sprintf("message:%d", message.ID)
	query := strings.TrimSpace(title)
	if query == "" {
		query = strings.TrimSpace(message.MeetingTitle)
	}
	if query == "" {
		query = strings.TrimSpace(message.Subject)
	}
	if query != "" {
		res, err := svc.SearchScopedEvents(ctx, caller, query, "", "", caller.Timezone)
		if err != nil {
			return nil, err
		}
		var match *calendarEvent
		for i := range res.Events {
			if res.Events[i].SourceRef == sourceRef {
				if match != nil {
					return nil, errJobConflict
				}
				match = &res.Events[i]
			}
		}
		if match != nil {
			return match, nil
		}
	}
	// Fallback: inspect a broad window around meeting_start (or now +/- 30 days) for source_ref match.
	loc, err := time.LoadLocation(caller.Timezone)
	if err != nil {
		loc = time.UTC
	}
	anchor := time.Now().In(loc)
	if t, perr := time.Parse(time.RFC3339, strings.TrimSpace(message.MeetingStart)); perr == nil {
		anchor = t.In(loc)
	} else if len(message.MeetingStart) >= 10 {
		if t, perr := time.ParseInLocation("2006-01-02", message.MeetingStart[:10], loc); perr == nil {
			anchor = t
		}
	}
	res, err := svc.ListScopedEvents(ctx, caller, anchor.AddDate(0, 0, -7).Format("2006-01-02"), anchor.AddDate(0, 0, 30).Format("2006-01-02"), caller.Timezone)
	if err != nil {
		return nil, err
	}
	var match *calendarEvent
	for i := range res.Events {
		if res.Events[i].SourceRef == sourceRef {
			if match != nil {
				return nil, errJobConflict
			}
			match = &res.Events[i]
		}
	}
	return match, nil
}

// POST /api/emails/{id}/calendar/reconcile — verifies and reconciles calendar_status='unknown'
// against Calendar MCP with mandatory expected_revision and persistent decision history (R50-L3).
func (api *mailAPI) reconcileMessageCalendar(w http.ResponseWriter, r *http.Request, store mailStore, message scopedMessage) {
	var in struct {
		ExpectedRevision int64  `json:"expected_revision"`
		Action           string `json:"action"` // "verify", "confirm_created", "confirm_absent"
		Apply            bool   `json:"apply"`  // for action=="verify": auto-resolve when found in Calendar MCP
		CalendarEventID  string `json:"calendar_event_id"`
		Note             string `json:"note"`
	}
	if !decodeMailInput(w, r, &in) {
		return
	}
	if in.ExpectedRevision <= 0 || in.ExpectedRevision != message.Revision {
		writeError(w, http.StatusConflict, "stale revision")
		return
	}
	if message.CalendarStatus != "unknown" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":           "сообщение не находится в состоянии calendar_status=unknown",
			"calendar_status": message.CalendarStatus,
		})
		return
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "verify" && action != "confirm_created" && action != "confirm_absent" {
		writeError(w, http.StatusBadRequest, "action должен быть verify, confirm_created или confirm_absent")
		return
	}
	note := truncate(cleanText(in.Note), 400)

	caller, settings, err := api.callerForRequest(r)
	if err != nil {
		writeActionError(w, err)
		return
	}

	var linkTitle, linkID, tz string
	err = db.QueryRowContext(r.Context(), `SELECT title,calendar_event_id,timezone FROM message_calendar_links WHERE owner_id=? AND message_id=? AND status='unknown'`, store.ownerID, message.ID).Scan(&linkTitle, &linkID, &tz)
	if err != nil {
		writeActionError(w, err)
		return
	}
	if tz != "" {
		caller.Timezone = tz
	}
	want := calendarCreateParams{Title: linkTitle, Start: message.MeetingStart, End: message.MeetingEnd, Timezone: tz, Source: "email", SourceRef: fmt.Sprintf("message:%d", message.ID)}
	var payload string
	err = db.QueryRowContext(r.Context(), `SELECT payload FROM durable_jobs WHERE owner_id=? AND message_id=? AND kind='calendar_message' AND status='dead' ORDER BY id DESC LIMIT 1`, store.ownerID, message.ID).Scan(&payload)
	if err == nil {
		var request queuedCalendar
		if json.Unmarshal([]byte(payload), &request) != nil || request.Create.SourceRef != want.SourceRef {
			writeError(w, 409, "calendar intent mismatch")
			return
		}
		want = request.Create
	} else if !errors.Is(err, sql.ErrNoRows) {
		writeActionError(w, err)
		return
	}
	matches := func(ev calendarEvent) bool {
		return (linkID == "" || linkID == ev.ID) && (message.CalendarEventID == "" || message.CalendarEventID == ev.ID) && matchesCreate(ev, want)
	}

	switch action {
	case "verify":
		found, err := api.findMessageEventInCalendar(r.Context(), caller, message, linkTitle)
		if err != nil {
			writeCalendarError(w, settings.Language, err)
			return
		}
		if found == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"verified":  true,
				"found":     false,
				"resolved":  false,
				"message":   message,
				"next_hint": "Событие не найдено в Calendar MCP; выберите confirm_absent для сброса или проверьте календарь вручную.",
			})
			return
		}
		if !matches(*found) {
			writeJSON(w, 200, map[string]any{"verified": false, "found": true, "resolved": false, "next_hint": "Параметры встречи не совпадают. Проверьте календарь вручную."})
			return
		}
		if !in.Apply {
			writeJSON(w, http.StatusOK, map[string]any{
				"verified": true,
				"found":    true,
				"resolved": false,
				"event":    found,
				"message":  message,
			})
			return
		}
		updated, err := applyMessageCalendarReconcile(r.Context(), store, message.ID, message.Revision, "created", found.ID, "verify_found", true, note, found)
		if err != nil {
			writeActionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"verified": true,
			"found":    true,
			"resolved": true,
			"event":    found,
			"message":  updated,
		})

	case "confirm_created":
		evID := strings.TrimSpace(in.CalendarEventID)
		if evID == "" {
			writeError(w, http.StatusBadRequest, "требуется calendar_event_id")
			return
		}
		svc := api.calendarService()
		if svc == nil {
			writeCalendarError(w, settings.Language, ErrNotConfigured{"сервис календаря"})
			return
		}
		ev, err := svc.GetScopedEvent(r.Context(), caller, evID, caller.Timezone)
		if err != nil {
			writeCalendarError(w, settings.Language, err)
			return
		}
		if ev.ID != evID || !matches(ev) {
			writeError(w, 409, "calendar intent mismatch")
			return
		}
		updated, err := applyMessageCalendarReconcile(r.Context(), store, message.ID, message.Revision, "created", ev.ID, "confirm_created", true, note, &ev)
		if err != nil {
			writeActionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"verified": true,
			"found":    true,
			"resolved": true,
			"event":    ev,
			"message":  updated,
		})

	case "confirm_absent":
		updated, err := applyMessageCalendarReconcile(r.Context(), store, message.ID, message.Revision, "failed", "", "confirm_absent", false, note, nil)
		if err != nil {
			writeActionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"verified": false,
			"found":    false,
			"resolved": true,
			"message":  updated,
		})
	}
}

func applyMessageCalendarReconcile(
	ctx context.Context,
	store mailStore,
	messageID, expectedRev int64,
	targetStatus, eventID, decision string,
	verifiedViaMCP bool,
	note string,
	ev *calendarEvent,
) (scopedMessage, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return scopedMessage{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `UPDATE messages
		SET calendar_status=?, calendar_event_id=?, revision=revision+1
		WHERE owner_id=? AND id=? AND revision=? AND calendar_status='unknown' AND deleted_at IS NULL`,
		targetStatus, eventID, store.ownerID, messageID, expectedRev)
	if err != nil {
		return scopedMessage{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return scopedMessage{}, errStalePreview
	}

	if targetStatus == "created" && ev != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE message_calendar_links
			SET status='created', calendar_event_id=?, title=?, start_rfc3339=?, end_rfc3339=?, last_error_code='', updated_at=unixepoch()
			WHERE owner_id=? AND message_id=?`,
			ev.ID, ev.Title, ev.StartRFC3339, ev.EndRFC3339, store.ownerID, messageID); err != nil {
			return scopedMessage{}, err
		}
	} else {
		if _, err = tx.ExecContext(ctx, `UPDATE message_calendar_links
			SET status='failed', calendar_event_id='', last_error_code='reconciled_absent', updated_at=unixepoch()
			WHERE owner_id=? AND message_id=?`,
			store.ownerID, messageID); err != nil {
			return scopedMessage{}, err
		}
	}

	if _, err = tx.ExecContext(ctx, `INSERT INTO calendar_reconciliations(
		owner_id, message_id, calendar_event_id, operation, decision, verified_via_mcp, previous_status, resolved_status, expected_revision, note)
		VALUES(?,?,?,'calendar_message',?,?,'unknown',?,?,?)`,
		store.ownerID, messageID, eventID, decision, boolToInt(verifiedViaMCP), targetStatus, expectedRev, note); err != nil {
		return scopedMessage{}, err
	}

	if err = tx.Commit(); err != nil {
		return scopedMessage{}, err
	}
	return store.get(ctx, messageID)
}

// GET /api/calendar/operations/unknown — lists unresolved standalone calendar operations
// (create/update/delete) and recent reconciliation history for the current owner.
func (api *mailAPI) listUnknownCalendarOperations(w http.ResponseWriter, r *http.Request) {
	ownerID := currentUser(r).ID
	includeResolved := r.URL.Query().Get("include_resolved") == "1"
	q := `SELECT id, operation_key, operation, event_id, title, start_rfc3339, end_rfc3339, timezone,
		status, resolved_decision, last_error_code, revision, created_at, updated_at
		FROM calendar_operations WHERE owner_id=?`
	if !includeResolved {
		q += ` AND status='unknown'`
	}
	q += ` ORDER BY id DESC LIMIT 100`
	rows, err := db.QueryContext(r.Context(), q, ownerID)
	if err != nil {
		writeActionError(w, err)
		return
	}
	defer rows.Close()
	ops := []calendarUnknownOperation{}
	for rows.Next() {
		var op calendarUnknownOperation
		var createdUnix, updatedUnix int64
		if err = rows.Scan(&op.ID, &op.OperationKey, &op.Operation, &op.EventID, &op.Title, &op.StartRFC3339,
			&op.EndRFC3339, &op.Timezone, &op.Status, &op.ResolvedDecision, &op.LastErrorCode, &op.Revision, &createdUnix, &updatedUnix); err != nil {
			writeActionError(w, err)
			return
		}
		op.CreatedAt = formatUnixOptional(createdUnix)
		op.UpdatedAt = formatUnixOptional(updatedUnix)
		ops = append(ops, op)
	}
	if err = rows.Err(); err != nil {
		writeActionError(w, err)
		return
	}
	history, err := listCalendarReconciliations(r.Context(), ownerID, 0)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"operations": ops,
		"history":    history,
	})
}

// POST /api/calendar/operations/{id}/reconcile — checks Calendar MCP and resolves a standalone
// unknown create/update/delete operation with mandatory expected_revision and decision audit.
func (api *mailAPI) reconcileCalendarOperation(w http.ResponseWriter, r *http.Request) {
	opID, ok := parseID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var in struct {
		ExpectedRevision int64  `json:"expected_revision"`
		Action           string `json:"action"` // "verify", "confirm_applied", "confirm_not_applied"
		Apply            bool   `json:"apply"`
		Note             string `json:"note"`
	}
	if !decodeMailInput(w, r, &in) {
		return
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "verify" && action != "confirm_applied" && action != "confirm_not_applied" {
		writeError(w, http.StatusBadRequest, "action должен быть verify, confirm_applied или confirm_not_applied")
		return
	}
	ownerID := currentUser(r).ID
	var op calendarUnknownOperation
	var createdUnix, updatedUnix int64
	err := db.QueryRowContext(r.Context(), `SELECT id, operation_key, operation, event_id, title, start_rfc3339, end_rfc3339, timezone,
		status, resolved_decision, last_error_code, revision, created_at, updated_at
		FROM calendar_operations WHERE owner_id=? AND id=?`, ownerID, opID).
		Scan(&op.ID, &op.OperationKey, &op.Operation, &op.EventID, &op.Title, &op.StartRFC3339,
			&op.EndRFC3339, &op.Timezone, &op.Status, &op.ResolvedDecision, &op.LastErrorCode, &op.Revision, &createdUnix, &updatedUnix)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "операция календаря не найдена")
		return
	}
	if err != nil {
		writeActionError(w, err)
		return
	}
	if in.ExpectedRevision <= 0 || in.ExpectedRevision != op.Revision {
		writeError(w, http.StatusConflict, "stale revision")
		return
	}
	if op.Status != "unknown" {
		writeError(w, http.StatusConflict, "операция уже разрешена")
		return
	}
	caller, settings, err := api.callerForRequest(r)
	if err != nil {
		writeActionError(w, err)
		return
	}
	note := truncate(cleanText(in.Note), 400)

	if action == "verify" {
		svc := api.calendarService()
		if svc == nil {
			writeCalendarError(w, settings.Language, ErrNotConfigured{"сервис календаря"})
			return
		}
		var foundEvent *calendarEvent
		var intent queuedCalendar
		var payload string
		err := db.QueryRowContext(r.Context(), `SELECT payload FROM durable_jobs WHERE owner_id=? AND kind=? AND dedupe_key=? AND status='dead'`, ownerID, "calendar_"+op.Operation, op.OperationKey).Scan(&payload)
		hasIntent := err == nil && json.Unmarshal([]byte(payload), &intent) == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			writeActionError(w, err)
			return
		}
		tz := op.Timezone
		if tz == "" {
			tz = caller.Timezone
		}
		if op.EventID != "" {
			ev, gerr := svc.GetScopedEvent(r.Context(), caller, op.EventID, tz)
			if gerr == nil {
				foundEvent = &ev
			} else {
				var toolErr CalendarToolError
				if !errors.As(gerr, &toolErr) || toolErr.Code != "not_found" {
					writeCalendarError(w, settings.Language, gerr)
					return
				}
			}
		} else if op.Operation == "create" && hasIntent && intent.Create.SourceRef != "" {
			res, serr := svc.SearchScopedEvents(r.Context(), caller, op.Title, "", "", tz)
			if serr != nil {
				writeCalendarError(w, settings.Language, serr)
				return
			}
			for i := range res.Events {
				if res.Events[i].SourceRef == intent.Create.SourceRef {
					if foundEvent != nil {
						writeError(w, 409, "ambiguous calendar events")
						return
					}
					foundEvent = &res.Events[i]
				}
			}
		}
		applied := op.Operation == "delete" && op.EventID != "" && foundEvent == nil
		if foundEvent != nil && hasIntent {
			switch op.Operation {
			case "create":
				applied = matchesCreate(*foundEvent, intent.Create) && (op.EventID == "" || op.EventID == foundEvent.ID)
			case "update":
				applied = matchesUpdate(*foundEvent, intent)
			}
		}
		if !in.Apply || !applied {
			writeJSON(w, 200, map[string]any{"verified": applied, "event_exists": foundEvent != nil, "inferred_applied": applied, "event": foundEvent, "resolved": false, "operation": op})
			return
		}
		decision := "confirm_applied"
		evID := op.EventID
		if foundEvent != nil {
			evID = foundEvent.ID
		}
		if err := commitCalendarOpReconcile(r.Context(), ownerID, op.ID, op.Revision, op.Operation, evID, decision, true, note); err != nil {
			writeActionError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"verified":         true,
			"event_exists":     foundEvent != nil,
			"inferred_applied": applied,
			"event":            foundEvent,
			"resolved":         true,
			"decision":         decision,
		})
		return
	}

	if err := commitCalendarOpReconcile(r.Context(), ownerID, op.ID, op.Revision, op.Operation, op.EventID, action, false, note); err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resolved": true,
		"decision": action,
	})
}

func commitCalendarOpReconcile(ctx context.Context, ownerID, opID, expectedRev int64, operation, eventID, decision string, verified bool, note string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE calendar_operations
		SET status='resolved', resolved_decision=?, event_id=CASE WHEN ?<>'' THEN ? ELSE event_id END, revision=revision+1, updated_at=unixepoch()
		WHERE owner_id=? AND id=? AND revision=? AND status='unknown'`,
		decision, eventID, eventID, ownerID, opID, expectedRev)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errStalePreview
	}
	if operation == "delete" && decision == "confirm_applied" && eventID != "" {
		if _, err = tx.ExecContext(ctx, `UPDATE messages SET calendar_event_id='',calendar_status='',revision=revision+1 WHERE owner_id=? AND calendar_event_id=? AND calendar_status='created'`, ownerID, eventID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM message_calendar_links WHERE owner_id=? AND calendar_event_id=? AND status='created'`, ownerID, eventID); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO calendar_reconciliations(
		owner_id, operation_id, calendar_event_id, operation, decision, verified_via_mcp, previous_status, resolved_status, expected_revision, note)
		VALUES(?,?,?,?,?,?,'unknown','resolved',?,?)`,
		ownerID, opID, eventID, "calendar_"+operation, decision, boolToInt(verified), expectedRev, note); err != nil {
		return err
	}
	return tx.Commit()
}

func calendarInstant(raw, tz string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	loc, err := time.LoadLocation(tz)
	if err != nil || tz == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("2006-01-02 15:04", raw, loc)
	if err != nil || t.Format("2006-01-02 15:04") != raw {
		return time.Time{}, false
	}
	// Ambiguous wall times require an explicit offset.
	for _, delta := range []time.Duration{-time.Hour, time.Hour} {
		if t.Add(delta).Format("2006-01-02 15:04") == raw {
			return time.Time{}, false
		}
	}
	return t, true
}

func matchesTime(expected, local, absolute, tz string) bool {
	want, ok := calendarInstant(expected, tz)
	if !ok {
		return false
	}
	if absolute == "" {
		absolute = local
	}
	got, ok := calendarInstant(absolute, tz)
	return ok && want.Equal(got)
}

func matchesCreate(ev calendarEvent, p calendarCreateParams) bool {
	if ev.ID == "" || p.SourceRef == "" || ev.SourceRef != p.SourceRef || ev.Source != p.Source || ev.Title != p.Title || ev.Description != p.Description || ev.Free != p.Free || ev.ExternalID != p.ExternalID || ev.Timezone != "" && ev.Timezone != p.Timezone {
		return false
	}
	if !matchesTime(p.Start, ev.Start, ev.StartRFC3339, p.Timezone) {
		return false
	}
	if p.End == "" && p.DurationMinutes > 0 {
		start, ok := calendarInstant(p.Start, p.Timezone)
		if !ok {
			return false
		}
		p.End = start.Add(time.Duration(p.DurationMinutes) * time.Minute).Format(time.RFC3339)
	}
	return matchesTime(p.End, ev.End, ev.EndRFC3339, p.Timezone)
}

func matchesUpdate(ev calendarEvent, p queuedCalendar) bool {
	u := p.Update
	if ev.ID != p.ID || u.ExpectedRevision == nil || ev.Revision != *u.ExpectedRevision+1 {
		return false
	}
	tz := p.Timezone
	if u.Timezone != nil {
		tz = *u.Timezone
	}
	return (u.Title == nil || *u.Title == ev.Title) && (u.Description == nil || *u.Description == ev.Description) &&
		(u.Free == nil || *u.Free == ev.Free) && (u.Timezone == nil || ev.Timezone == tz) &&
		(u.Start == nil || matchesTime(*u.Start, ev.Start, ev.StartRFC3339, tz)) &&
		(u.End == nil || matchesTime(*u.End, ev.End, ev.EndRFC3339, tz))
}

// --- Safe DLQ Retention & Archiving Policy ---

func defaultDLQRetention() time.Duration {
	days := getenvInt("DLQ_RETENTION_DAYS", 14)
	if days < 1 {
		days = 1
	}
	if days > 365 {
		days = 365
	}
	return time.Duration(days) * 24 * time.Hour
}

const safeArchiveErrorSQL = `CASE WHEN error_code IN ('lease_expired','send_unknown','calendar_outcome_unknown','ai_unavailable','cancelled','account_changed','resource_changed','sync_disabled','calendar_unavailable','calendar_not_configured','calendar_auth_failed','analysis_unavailable','draft_failed','imap_error','imap_auth_failed') THEN error_code ELSE 'redacted' END`

// archiveDeadJobs moves dead jobs older than cutoffMs whose referenced messages are NOT
// still in an unresolved uncertain state (send_unknown / calendar_status='unknown') into
// durable_jobs_archive, redacting payload/result/lease_token/session_hash.
func archiveDeadJobs(ctx context.Context, database *sql.DB, ownerID int64, cutoffMs int64) (int64, error) {
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	filter := `status='dead' AND updated_at<=?
		AND (?=0 OR owner_id=?)
		AND (message_id IS NULL OR NOT EXISTS (
			SELECT 1 FROM messages m
			WHERE m.owner_id=durable_jobs.owner_id AND m.id=durable_jobs.message_id
			  AND (m.status IN ('sending','send_unknown') OR m.calendar_status IN ('adding','unknown') OR EXISTS(SELECT 1 FROM message_calendar_links l WHERE l.owner_id=m.owner_id AND l.message_id=m.id AND l.status IN ('adding','unknown')))
		))
		AND (kind NOT IN ('calendar_create','calendar_update','calendar_delete') OR NOT EXISTS (
			SELECT 1 FROM calendar_operations o WHERE o.owner_id=durable_jobs.owner_id AND o.status='unknown'
		))`

	if _, err = tx.ExecContext(ctx, `INSERT INTO durable_jobs_archive(
		id, owner_id, account_id, message_id, kind, status, attempts, max_attempts, error_code, created_at, finished_at)
		SELECT id, owner_id, account_id, message_id, kind, status, attempts, max_attempts,
		`+safeArchiveErrorSQL+`,
		created_at, updated_at
		FROM durable_jobs WHERE `+filter, cutoffMs, ownerID, ownerID); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM durable_jobs WHERE `+filter, cutoffMs, ownerID, ownerID)
	if err != nil {
		return 0, err
	}
	archived, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	// Only retain bounded, redacted monitoring data. Reconciliation history is separate.
	if _, err = tx.ExecContext(ctx, `DELETE FROM durable_jobs_archive WHERE id IN (
		SELECT id FROM (SELECT id,row_number() OVER(PARTITION BY owner_id ORDER BY archived_at DESC,id DESC) AS rn
		FROM durable_jobs_archive WHERE (?=0 OR owner_id=?)) WHERE rn>5000)`, ownerID, ownerID); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return archived, nil
}

func (q *jobQueue) handleListDLQArchive(w http.ResponseWriter, r *http.Request) {
	ownerID := currentUser(r).ID
	rows, err := q.db.QueryContext(r.Context(), `SELECT id, coalesce(account_id,0), coalesce(message_id,0), kind, status, attempts, max_attempts, `+safeArchiveErrorSQL+`, created_at, finished_at, archived_at
		FROM durable_jobs_archive WHERE owner_id=? ORDER BY archived_at DESC, id DESC LIMIT 200`, ownerID)
	if err != nil {
		writeActionError(w, err)
		return
	}
	defer rows.Close()
	out := []archivedDeadJob{}
	for rows.Next() {
		var item archivedDeadJob
		var archivedUnix int64
		if err = rows.Scan(&item.ID, &item.AccountID, &item.MessageID, &item.Kind, &item.Status, &item.Attempts, &item.MaxAttempts, &item.ErrorCode, &item.CreatedAtMs, &item.FinishedAt, &archivedUnix); err != nil {
			writeActionError(w, err)
			return
		}
		item.ArchivedAt = formatUnixOptional(archivedUnix)
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"retention_days": int(defaultDLQRetention().Hours() / 24),
		"archived":       out,
	})
}

func (q *jobQueue) handleArchiveDLQ(w http.ResponseWriter, r *http.Request) {
	var in struct {
		MinAgeSeconds int64 `json:"min_age_seconds"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, 400, "invalid archive request")
			return
		}
	}
	if in.MinAgeSeconds < 0 || in.MinAgeSeconds > 365*86400 {
		writeError(w, http.StatusBadRequest, "min_age_seconds должен быть от 0 до 31536000")
		return
	}
	if in.MinAgeSeconds == 0 {
		in.MinAgeSeconds = int64(defaultDLQRetention().Seconds())
	}
	cutoffMs := q.now().Add(-time.Duration(in.MinAgeSeconds) * time.Second).UnixMilli()
	archived, err := archiveDeadJobs(r.Context(), q.db, currentUser(r).ID, cutoffMs)
	if err != nil {
		writeActionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"archived":       archived,
		"retention_days": int(defaultDLQRetention().Hours() / 24),
	})
}
