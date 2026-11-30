// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// The user's own calendars over CalDAV (internal/calfeed, docs/data.md "Calendars"): accounts,
// the calendars each holds, and the events of the fetched window. An account's app password is
// stored sealed (internal/sealed); the store never sees it in the clear.

// CalendarAccount is one CalDAV account of a user.
type CalendarAccount struct {
	ID       int64
	UserID   int64
	URL      string
	Username string
	Secret   []byte // the sealed app password
	Created  time.Time
	SyncedAt time.Time // the last fetch, good or not (zero: never)
	OKAt     time.Time // the last good fetch
	Error    string    // why the last fetch failed; empty after a good one
}

// CalendarSource is one calendar of an account.
type CalendarSource struct {
	ID        int64
	AccountID int64
	Href      string
	Name      string
	Color     string // #rrggbb, or empty
	Enabled   bool
	ReadOnly  bool // the server does not let the user write to it
	Events    int  // events stored for it
}

// CalendarEntry is one occurrence of an event: timed (Start, End) or all-day (StartDay to
// EndDay, exclusive, as local dates). Href and ETag name the CalDAV object it came from;
// Recurring says that object holds a series (or moved instances of one).
type CalendarEntry struct {
	SourceID         int64
	UID              string
	AllDay           bool
	Start, End       time.Time
	StartDay, EndDay string
	Title, Location  string
	Description      string
	Href, ETag       string
	Recurring        bool
	// Read back: the source's name, colour and whether it is read-only.
	Calendar, Color string
	ReadOnly        bool
}

func unixOrZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}

const calendarAccountCols = `id, user_id, url, username, secret, created_at, synced_at, ok_at, error`

func scanCalendarAccount(row interface{ Scan(...any) error }) (CalendarAccount, error) {
	var a CalendarAccount
	var created, synced, ok int64
	if err := row.Scan(&a.ID, &a.UserID, &a.URL, &a.Username, &a.Secret, &created, &synced, &ok, &a.Error); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return a, ErrNotFound
		}
		return a, err
	}
	a.Created, a.SyncedAt, a.OKAt = time.Unix(created, 0), unixOrZero(synced), unixOrZero(ok)
	return a, nil
}

// AddCalendarAccount stores a new account with its sealed secret and returns its id.
func (s *Store) AddCalendarAccount(ctx context.Context, a CalendarAccount) (int64, error) {
	res, err := s.db.W.ExecContext(ctx, `INSERT INTO calendar_accounts (user_id, url, username, secret, created_at)
		VALUES (?, ?, ?, ?, ?)`, a.UserID, a.URL, a.Username, a.Secret, s.now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// CalendarAccount returns user's account id.
func (s *Store) CalendarAccount(ctx context.Context, user, id int64) (CalendarAccount, error) {
	return scanCalendarAccount(s.db.R.QueryRowContext(ctx,
		`SELECT `+calendarAccountCols+` FROM calendar_accounts WHERE id = ? AND user_id = ?`, id, user))
}

func (s *Store) calendarAccounts(ctx context.Context, where string, args ...any) ([]CalendarAccount, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+calendarAccountCols+` FROM calendar_accounts `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarAccount
	for rows.Next() {
		a, err := scanCalendarAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CalendarAccounts lists user's accounts.
func (s *Store) CalendarAccounts(ctx context.Context, user int64) ([]CalendarAccount, error) {
	return s.calendarAccounts(ctx, `WHERE user_id = ?`, user)
}

// AllCalendarAccounts lists every account on the server (the refresher).
func (s *Store) AllCalendarAccounts(ctx context.Context) ([]CalendarAccount, error) {
	return s.calendarAccounts(ctx, ``)
}

// UpdateCalendarAccount changes an account's URL, user name and sealed secret.
func (s *Store) UpdateCalendarAccount(ctx context.Context, a CalendarAccount) error {
	res, err := s.db.W.ExecContext(ctx, `UPDATE calendar_accounts SET url = ?, username = ?, secret = ? WHERE id = ? AND user_id = ?`,
		a.URL, a.Username, a.Secret, a.ID, a.UserID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteCalendarAccount removes user's account with its calendars and their events.
func (s *Store) DeleteCalendarAccount(ctx context.Context, user, id int64) error {
	res, err := s.db.W.ExecContext(ctx, `DELETE FROM calendar_accounts WHERE id = ? AND user_id = ?`, id, user)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkCalendarSync records a fetch of the account: its error, or a good fetch.
func (s *Store) MarkCalendarSync(ctx context.Context, id int64, fetchErr error) error {
	now := s.now().Unix()
	if fetchErr != nil {
		_, err := s.db.W.ExecContext(ctx, `UPDATE calendar_accounts SET synced_at = ?, error = ? WHERE id = ?`, now, fetchErr.Error(), id)
		return err
	}
	_, err := s.db.W.ExecContext(ctx, `UPDATE calendar_accounts SET synced_at = ?, ok_at = ?, error = '' WHERE id = ?`, now, now, id)
	return err
}

// SetCalendarSources records the calendars an account holds now: new ones come in switched on,
// known ones keep their switch and take the new name and colour, and calendars gone from the
// account are removed with their events.
func (s *Store) SetCalendarSources(ctx context.Context, account int64, found []CalendarSource) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		keep := map[string]bool{}
		for _, c := range found {
			keep[c.Href] = true
			if _, err := tx.ExecContext(ctx, `INSERT INTO calendar_sources (account_id, href, name, color, read_only) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (account_id, href) DO UPDATE SET name = excluded.name, color = excluded.color, read_only = excluded.read_only`,
				account, c.Href, c.Name, c.Color, c.ReadOnly); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, href FROM calendar_sources WHERE account_id = ?`, account)
		if err != nil {
			return err
		}
		var gone []int64
		for rows.Next() {
			var id int64
			var href string
			if err := rows.Scan(&id, &href); err != nil {
				rows.Close()
				return err
			}
			if !keep[href] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		for _, id := range gone {
			if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_sources WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// CalendarSources lists an account's calendars with how many events each has stored.
func (s *Store) CalendarSources(ctx context.Context, account int64) ([]CalendarSource, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT c.id, c.account_id, c.href, c.name, c.color, c.enabled, c.read_only,
		(SELECT COUNT(*) FROM calendar_events e WHERE e.source_id = c.id)
		FROM calendar_sources c WHERE c.account_id = ? ORDER BY c.name, c.id`, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarSource
	for rows.Next() {
		var c CalendarSource
		if err := rows.Scan(&c.ID, &c.AccountID, &c.Href, &c.Name, &c.Color, &c.Enabled, &c.ReadOnly, &c.Events); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetCalendarSourceEnabled switches user's calendar on or off; it returns its account.
func (s *Store) SetCalendarSourceEnabled(ctx context.Context, user, id int64, on bool) (int64, error) {
	var account int64
	err := s.db.R.QueryRowContext(ctx, `SELECT c.account_id FROM calendar_sources c JOIN calendar_accounts a ON a.id = c.account_id
		WHERE c.id = ? AND a.user_id = ?`, id, user).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	_, err = s.db.W.ExecContext(ctx, `UPDATE calendar_sources SET enabled = ? WHERE id = ?`, on, id)
	return account, err
}

// ReplaceCalendarEvents puts entries in place of everything stored for the calendar.
func (s *Store) ReplaceCalendarEvents(ctx context.Context, source int64, entries []CalendarEntry) error {
	return s.db.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM calendar_events WHERE source_id = ?`, source); err != nil {
			return err
		}
		st, err := tx.PrepareContext(ctx, `INSERT INTO calendar_events (source_id, uid, all_day, start_at, end_at, start_day, end_day,
			title, location, description, href, etag, recurring) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer st.Close()
		for _, e := range entries {
			var start, end int64
			if !e.AllDay {
				start, end = e.Start.Unix(), e.End.Unix()
			}
			if _, err := st.ExecContext(ctx, source, e.UID, e.AllDay, start, end, e.StartDay, e.EndDay,
				e.Title, e.Location, e.Description, e.Href, e.ETag, e.Recurring); err != nil {
				return err
			}
		}
		return nil
	})
}

// CalendarEntries returns user's events on switched-on calendars that overlap the span: timed
// ones overlapping [from, to), all-day ones overlapping the days [fromDay, toDay] (dates).
// All-day ones come first by date, then timed ones by start; callers that mix them order them
// in the user's zone.
func (s *Store) CalendarEntries(ctx context.Context, user int64, from, to time.Time, fromDay, toDay string) ([]CalendarEntry, error) {
	rows, err := s.db.R.QueryContext(ctx, `SELECT `+calendarEntryCols+`
		FROM calendar_events e JOIN calendar_sources c ON c.id = e.source_id JOIN calendar_accounts a ON a.id = c.account_id
		WHERE a.user_id = ? AND c.enabled = 1 AND (
			(e.all_day = 0 AND e.end_at > ? AND e.start_at < ?) OR
			(e.all_day = 1 AND e.end_day > ? AND e.start_day <= ?))
		ORDER BY e.all_day DESC, e.start_day, e.start_at`, user, from.Unix(), to.Unix(), fromDay, toDay)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CalendarEntry
	for rows.Next() {
		e, err := scanCalendarEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

const calendarEntryCols = `e.source_id, e.uid, e.all_day, e.start_at, e.end_at, e.start_day, e.end_day,
		e.title, e.location, e.description, e.href, e.etag, e.recurring, c.name, c.color, c.read_only`

func scanCalendarEntry(row interface{ Scan(...any) error }) (CalendarEntry, error) {
	var e CalendarEntry
	var start, end int64
	if err := row.Scan(&e.SourceID, &e.UID, &e.AllDay, &start, &end, &e.StartDay, &e.EndDay,
		&e.Title, &e.Location, &e.Description, &e.Href, &e.ETag, &e.Recurring, &e.Calendar, &e.Color, &e.ReadOnly); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return e, ErrNotFound
		}
		return e, err
	}
	if !e.AllDay {
		e.Start, e.End = time.Unix(start, 0), time.Unix(end, 0)
	}
	return e, nil
}

// CalendarEntryByHref returns the first stored occurrence of the object href in user's
// calendar source.
func (s *Store) CalendarEntryByHref(ctx context.Context, user, source int64, href string) (CalendarEntry, error) {
	return scanCalendarEntry(s.db.R.QueryRowContext(ctx, `SELECT `+calendarEntryCols+`
		FROM calendar_events e JOIN calendar_sources c ON c.id = e.source_id JOIN calendar_accounts a ON a.id = c.account_id
		WHERE a.user_id = ? AND e.source_id = ? AND e.href = ? ORDER BY e.all_day DESC, e.start_day, e.start_at LIMIT 1`,
		user, source, href))
}

// CalendarSourceOf returns user's calendar source id.
func (s *Store) CalendarSourceOf(ctx context.Context, user, id int64) (CalendarSource, error) {
	var c CalendarSource
	err := s.db.R.QueryRowContext(ctx, `SELECT c.id, c.account_id, c.href, c.name, c.color, c.enabled, c.read_only
		FROM calendar_sources c JOIN calendar_accounts a ON a.id = c.account_id WHERE c.id = ? AND a.user_id = ?`, id, user).
		Scan(&c.ID, &c.AccountID, &c.Href, &c.Name, &c.Color, &c.Enabled, &c.ReadOnly)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}
