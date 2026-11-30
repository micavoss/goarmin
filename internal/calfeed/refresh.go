// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package calfeed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/micavoss/goarmin/internal/sealed"
	"github.com/micavoss/goarmin/internal/store"
)

// Options configures a Refresher.
type Options struct {
	Store *store.Store
	Box   *sealed.Box
	// Interval between fetches of every account (15 min).
	Interval time.Duration
	// Back and Ahead span the fetched window around now (92 days each: the Calendar page shows
	// up to three months).
	Back, Ahead time.Duration
	// Base is the transport under goarmin's User-Agent wrapper (tests); nil is the default.
	Base   http.RoundTripper
	Now    func() time.Time
	Logger *slog.Logger
}

// Refresher keeps every account's events in the store fresh.
type Refresher struct {
	opt  Options
	kick chan int64
	mu   sync.Mutex // one fetch at a time
}

// ErrSecret is an account whose sealed app password this server cannot open any more.
var ErrSecret = errors.New("the app password must be entered again (this server's key changed, for example after a restore elsewhere)")

// New builds a refresher.
func New(opt Options) *Refresher {
	if opt.Interval <= 0 {
		opt.Interval = 15 * time.Minute
	}
	if opt.Back <= 0 {
		opt.Back = 92 * 24 * time.Hour
	}
	if opt.Ahead <= 0 {
		opt.Ahead = 92 * 24 * time.Hour
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Refresher{opt: opt, kick: make(chan int64, 16)}
}

// Seal seals an app password for the store.
func (r *Refresher) Seal(password string) []byte { return r.opt.Box.Seal(password) }

// Open opens a sealed app password (ErrSecret when this server's key does not open it).
func (r *Refresher) Open(sealed []byte) (string, error) {
	pw, err := r.opt.Box.Open(sealed)
	if err != nil {
		return "", ErrSecret
	}
	return pw, nil
}

// Connect signs in with a and lists its calendars, without storing anything.
func (r *Refresher) Connect(ctx context.Context, a Account) ([]Calendar, error) {
	return Discover(ctx, a, r.opt.Base)
}

// Account opens a stored account's app password for a request.
func (r *Refresher) Account(a store.CalendarAccount) (Account, error) {
	pw, err := r.Open(a.Secret)
	if err != nil {
		return Account{}, err
	}
	return Account{URL: a.URL, Username: a.Username, Password: pw}, nil
}

// Base is the transport under goarmin's User-Agent wrapper (nil: the default).
func (r *Refresher) Base() http.RoundTripper { return r.opt.Base }

// RefreshSource fetches one calendar of an account again, right after goarmin wrote to it, so
// the Calendar page and the watch see the change at once.
func (r *Refresher) RefreshSource(ctx context.Context, a store.CalendarAccount, s store.CalendarSource) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	acct, err := r.Account(a)
	if err != nil {
		return err
	}
	now := r.opt.Now()
	entries, err := Fetch(ctx, acct, r.opt.Base, s.Href, now.Add(-r.opt.Back), now.Add(r.opt.Ahead), Zone(ctx, r.opt.Store, a.UserID))
	if err != nil {
		return err
	}
	return r.opt.Store.ReplaceCalendarEvents(ctx, s.ID, entries)
}

// Now is the refresher's clock.
func (r *Refresher) Now() time.Time { return r.opt.Now() }

// Kick asks for a fetch of one account soon (after it was added or changed).
func (r *Refresher) Kick(id int64) {
	select {
	case r.kick <- id:
	default:
	}
}

// Run fetches every account shortly after it starts and then every Interval, and kicked ones at
// once, until ctx ends.
func (r *Refresher) Run(ctx context.Context) {
	first := time.NewTimer(10 * time.Second)
	defer first.Stop()
	t := time.NewTicker(r.opt.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			r.all(ctx)
		case <-t.C:
			r.all(ctx)
		case id := <-r.kick:
			accts, err := r.opt.Store.AllCalendarAccounts(ctx)
			if err != nil {
				continue
			}
			for _, a := range accts {
				if a.ID == id {
					_ = r.Refresh(ctx, a)
				}
			}
		}
	}
}

func (r *Refresher) all(ctx context.Context) {
	accts, err := r.opt.Store.AllCalendarAccounts(ctx)
	if err != nil {
		r.opt.Logger.Warn("calendar: listing the accounts", "err", err)
		return
	}
	for _, a := range accts {
		if ctx.Err() != nil {
			return
		}
		_ = r.Refresh(ctx, a)
	}
}

// Refresh fetches one account now: it signs in, takes the calendars it holds now, and replaces
// the events of each switched-on one. A calendar that fails keeps its last events; the account
// records the first failure, or a good fetch.
func (r *Refresher) Refresh(ctx context.Context, a store.CalendarAccount) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.refresh(ctx, a)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if merr := r.opt.Store.MarkCalendarSync(context.WithoutCancel(ctx), a.ID, err); merr != nil {
		return merr
	}
	if err != nil {
		r.opt.Logger.Warn("calendar: fetch failed", "account", a.ID, "err", err)
	} else {
		r.opt.Logger.Info("calendar: fetched", "account", a.ID)
	}
	return err
}

func (r *Refresher) refresh(ctx context.Context, a store.CalendarAccount) error {
	pw, err := r.opt.Box.Open(a.Secret)
	if err != nil {
		return ErrSecret
	}
	acct := Account{URL: a.URL, Username: a.Username, Password: pw}
	cals, err := Discover(ctx, acct, r.opt.Base)
	if err != nil {
		return err
	}
	found := make([]store.CalendarSource, len(cals))
	for i, c := range cals {
		found[i] = store.CalendarSource{Href: c.Href, Name: c.Name, Color: c.Color, ReadOnly: c.ReadOnly}
	}
	if err := r.opt.Store.SetCalendarSources(ctx, a.ID, found); err != nil {
		return err
	}
	srcs, err := r.opt.Store.CalendarSources(ctx, a.ID)
	if err != nil {
		return err
	}
	loc := Zone(ctx, r.opt.Store, a.UserID)
	now := r.opt.Now()
	from, to := now.Add(-r.opt.Back), now.Add(r.opt.Ahead)
	var first error
	for _, s := range srcs {
		if !s.Enabled {
			continue
		}
		entries, err := Fetch(ctx, acct, r.opt.Base, s.Href, from, to, loc)
		if err == nil {
			err = r.opt.Store.ReplaceCalendarEvents(ctx, s.ID, entries)
		}
		if err != nil && first == nil {
			first = fmt.Errorf("%s: %w", s.Name, err)
		}
	}
	return first
}
