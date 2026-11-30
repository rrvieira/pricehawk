// Package store keeps the products watched, what their checks found and the
// history of their prices, and the settings, in SQLite.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/rrvieira/pricehawk/internal/product"
	"github.com/rrvieira/pricehawk/internal/settings"
	"github.com/rrvieira/pricehawk/internal/shop"

	_ "modernc.org/sqlite" // Registers the "sqlite" database/sql driver.
)

// migrations bring the schema up to date: migration i takes a database from
// version i, as recorded in its user_version, to version i+1. Once released,
// a migration must never change: add another one instead.
var migrations = [][]string{
	{
		// The products watched. attributes holds a JSON array of
		// shop.Attribute. Amounts are in cents, along with their currency,
		// which is empty when the amount is unknown. The availability and
		// problem strings are those of shop.Availability and
		// product.Problem.
		`CREATE TABLE products (
	id                 INTEGER PRIMARY KEY,
	url                TEXT NOT NULL UNIQUE,
	shop               TEXT NOT NULL,
	item_id            TEXT NOT NULL,
	name               TEXT NOT NULL,
	image_url          TEXT NOT NULL,
	attributes         TEXT NOT NULL,
	watch_stock        INTEGER NOT NULL,
	watch_price        INTEGER NOT NULL,
	target_cents       INTEGER NOT NULL,
	other_sellers      INTEGER NOT NULL,
	interval_minutes   INTEGER NOT NULL,
	paused             INTEGER NOT NULL,
	read_at            TIMESTAMP NOT NULL,
	price_cents        INTEGER NOT NULL,
	price_currency     TEXT NOT NULL,
	availability       TEXT NOT NULL,
	seller             TEXT NOT NULL,
	checked_at         TIMESTAMP NOT NULL,
	next_check         TIMESTAMP NOT NULL,
	failures           INTEGER NOT NULL,
	failing_since      TIMESTAMP,
	problem            TEXT NOT NULL,
	error              TEXT NOT NULL,
	failure_alerted    INTEGER NOT NULL,
	told_buyable       INTEGER NOT NULL,
	told_price_cents   INTEGER NOT NULL,
	told_price_currency TEXT NOT NULL,
	created_at         TIMESTAMP NOT NULL
)`,
		// The history of each product: a row whenever its price or
		// availability changed, in the order they were read.
		`CREATE TABLE observations (
	id             INTEGER PRIMARY KEY,
	product_id     INTEGER NOT NULL REFERENCES products (id) ON DELETE CASCADE,
	at             TIMESTAMP NOT NULL,
	price_cents    INTEGER NOT NULL,
	price_currency TEXT NOT NULL,
	availability   TEXT NOT NULL
)`,
		`CREATE INDEX observations_by_product ON observations (product_id, id)`,
		// The settings, as a JSON settings.Settings, in a single row.
		`CREATE TABLE settings (
	id         INTEGER PRIMARY KEY CHECK (id = 1),
	value      TEXT NOT NULL,
	updated_at TIMESTAMP NOT NULL
)`,
	},
}

// ErrDuplicate is returned when adding a product that is watched already.
var ErrDuplicate = errors.New("this product is watched already")

// Store is a SQLite database of products.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens, creating it if needed, the SQLite database at path.
func Open(ctx context.Context, path string) (*Store, error) {
	// The settings hold the bot token: a new database is made readable by
	// its owner only, and SQLite gives its -wal and -shm files the same
	// mode. If this fails, opening the database below reports why.
	if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		_ = f.Close() // Nothing was written.
	}

	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, fmt.Errorf("store: opening %s: %w", path, err)
	}
	// SQLite allows one writer at a time; a single connection avoids
	// SQLITE_BUSY errors altogether.
	db.SetMaxOpenConns(1)

	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("store: initializing %s: %w", path, err), db.Close())
	}
	return &Store{db: db, now: time.Now}, nil
}

// migrate runs the migrations db has not run yet, each in a transaction.
func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for ; version < len(migrations); version++ {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// PRAGMA statements take no parameters.
		for _, stmt := range append(migrations[version], fmt.Sprintf(`PRAGMA user_version = %d`, version+1)) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return errors.Join(fmt.Errorf("migrating to version %d: %w", version+1, err), tx.Rollback())
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error {
	return s.db.Close()
}

// AddProduct saves p, a new product, with its first observation, and
// returns it with its ID. It returns ErrDuplicate when a product with the
// same URL is watched already.
func (s *Store) AddProduct(ctx context.Context, p product.Product) (product.Product, error) {
	attrs, err := json.Marshal(orEmpty(p.Attributes))
	if err != nil {
		return product.Product{}, fmt.Errorf("store: adding product: %w", err)
	}
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		switch err := tx.QueryRowContext(ctx, `SELECT id FROM products WHERE url = ?`, p.URL).Scan(&id); {
		case err == nil:
			return ErrDuplicate
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("store: adding product: %w", err)
		}

		st := p.State
		res, err := tx.ExecContext(ctx, `INSERT INTO products (
	url, shop, item_id, name, image_url, attributes,
	watch_stock, watch_price, target_cents, other_sellers, interval_minutes, paused,
	read_at, price_cents, price_currency, availability, seller, checked_at, next_check,
	failures, failing_since, problem, error, failure_alerted,
	told_buyable, told_price_cents, told_price_currency, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.URL, p.Shop(), p.ItemID, p.Name, p.ImageURL, string(attrs),
			p.Watch.Stock, p.Watch.Price, p.Watch.Target, p.Watch.OtherSellers, minutes(p.Interval), p.Paused,
			st.ReadAt.UTC(), st.Price.Cents, st.Price.Currency, string(st.Availability), st.Seller, st.CheckedAt.UTC(), st.NextCheck.UTC(),
			st.Failures, nullTime(st.FailingSince), string(st.Problem), st.Error, st.FailureAlerted,
			st.Told.Buyable, st.Told.Price.Cents, st.Told.Price.Currency, p.CreatedAt.UTC(),
		)
		if err != nil {
			return fmt.Errorf("store: adding product: %w", err)
		}
		if p.ID, err = res.LastInsertId(); err != nil {
			return fmt.Errorf("store: adding product: %w", err)
		}
		return addObservation(ctx, tx, p.ID, product.Observation{At: st.ReadAt, Price: st.Price, Availability: st.Availability})
	})
	if err != nil {
		return product.Product{}, err
	}
	return p, nil
}

// Products returns every product, in the order they were added.
func (s *Store) Products(ctx context.Context) ([]product.Product, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+productColumns+` FROM products ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	defer rows.Close()

	products := []product.Product{}
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, err
		}
		products = append(products, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return products, nil
}

// Product returns the product with the given ID, reporting false when there
// is none.
func (s *Store) Product(ctx context.Context, id int64) (product.Product, bool, error) {
	p, err := scanProduct(s.db.QueryRowContext(ctx, `SELECT `+productColumns+` FROM products WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return product.Product{}, false, nil
	}
	if err != nil {
		return product.Product{}, false, err
	}
	return p, true, nil
}

// SaveWatch saves what the user sets of p: what to watch, how often, whether
// it is paused, and when it is checked next. It reports false when there is
// no such product.
func (s *Store) SaveWatch(ctx context.Context, p product.Product) (bool, error) {
	return s.update(ctx, p.ID, `UPDATE products SET
	watch_stock = ?, watch_price = ?, target_cents = ?, other_sellers = ?, interval_minutes = ?, paused = ?, next_check = ?
WHERE id = ?`,
		p.Watch.Stock, p.Watch.Price, p.Watch.Target, p.Watch.OtherSellers, minutes(p.Interval), p.Paused, p.State.NextCheck.UTC(), p.ID)
}

// SaveState saves st as the state of the product with the given ID, along
// with obs, when not nil, as its latest observation. It reports false when
// there is no such product, as when it was deleted while checked.
func (s *Store) SaveState(ctx context.Context, id int64, st product.State, obs *product.Observation) (bool, error) {
	var found bool
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE products SET
	read_at = ?, price_cents = ?, price_currency = ?, availability = ?, seller = ?, checked_at = ?, next_check = ?,
	failures = ?, failing_since = ?, problem = ?, error = ?, failure_alerted = ?,
	told_buyable = ?, told_price_cents = ?, told_price_currency = ?
WHERE id = ?`,
			st.ReadAt.UTC(), st.Price.Cents, st.Price.Currency, string(st.Availability), st.Seller, st.CheckedAt.UTC(), st.NextCheck.UTC(),
			st.Failures, nullTime(st.FailingSince), string(st.Problem), st.Error, st.FailureAlerted,
			st.Told.Buyable, st.Told.Price.Cents, st.Told.Price.Currency, id)
		if err != nil {
			return fmt.Errorf("store: saving the state of product %d: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: saving the state of product %d: %w", id, err)
		}
		if found = n > 0; !found || obs == nil {
			return nil
		}
		return addObservation(ctx, tx, id, *obs)
	})
	return found, err
}

// SetNextChecks changes when the products with the given IDs are checked
// next.
func (s *Store) SetNextChecks(ctx context.Context, next map[int64]time.Time) error {
	if len(next) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for id, at := range next {
			if _, err := tx.ExecContext(ctx, `UPDATE products SET next_check = ? WHERE id = ?`, at.UTC(), id); err != nil {
				return fmt.Errorf("store: scheduling product %d: %w", id, err)
			}
		}
		return nil
	})
}

// SetFailureAlerted records whether the failures of the products with the
// given IDs were told.
func (s *Store) SetFailureAlerted(ctx context.Context, ids []int64, alerted bool) error {
	if len(ids) == 0 {
		return nil
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `UPDATE products SET failure_alerted = ? WHERE id = ?`, alerted, id); err != nil {
				return fmt.Errorf("store: product %d: %w", id, err)
			}
		}
		return nil
	})
}

// DeleteProduct deletes the product with the given ID, and its history. It
// reports false when there is no such product.
func (s *Store) DeleteProduct(ctx context.Context, id int64) (bool, error) {
	return s.update(ctx, id, `DELETE FROM products WHERE id = ?`, id)
}

// Histories returns the observations of every product, oldest first, by
// product ID.
func (s *Store) Histories(ctx context.Context) (map[int64][]product.Observation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT product_id, at, price_cents, price_currency, availability FROM observations ORDER BY product_id, id`)
	if err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	defer rows.Close()

	histories := map[int64][]product.Observation{}
	for rows.Next() {
		var (
			id           int64
			o            product.Observation
			availability string
		)
		if err := rows.Scan(&id, &o.At, &o.Price.Cents, &o.Price.Currency, &availability); err != nil {
			return nil, fmt.Errorf("store: %w", err)
		}
		o.Availability = shop.Availability(availability)
		histories[id] = append(histories[id], o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	return histories, nil
}

// Settings returns the settings saved last. A field that the version of
// pricehawk that saved them did not have yet takes its default. It reports
// false when no settings were ever saved.
func (s *Store) Settings(ctx context.Context) (settings.Settings, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE id = 1`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return settings.Settings{}, false, nil
	}
	if err != nil {
		return settings.Settings{}, false, fmt.Errorf("store: loading settings: %w", err)
	}
	st := settings.Defaults()
	if err := json.Unmarshal([]byte(value), &st); err != nil {
		return settings.Settings{}, false, fmt.Errorf("store: decoding settings: %w", err)
	}
	return st, true, nil
}

// SaveSettings saves st in place of the settings saved before.
func (s *Store) SaveSettings(ctx context.Context, st settings.Settings) error {
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("store: saving settings: %w", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (id, value, updated_at) VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		string(b), s.now().UTC(),
	); err != nil {
		return fmt.Errorf("store: saving settings: %w", err)
	}
	return nil
}

const productColumns = `id, url, item_id, name, image_url, attributes,
	watch_stock, watch_price, target_cents, other_sellers, interval_minutes, paused,
	read_at, price_cents, price_currency, availability, seller, checked_at, next_check,
	failures, failing_since, problem, error, failure_alerted,
	told_buyable, told_price_cents, told_price_currency, created_at`

// scanProduct reads the productColumns of a row.
func scanProduct(row interface{ Scan(...any) error }) (product.Product, error) {
	var (
		p                     product.Product
		st                    = &p.State
		attrs                 string
		interval              int
		availability, problem string
		failingSince          sql.NullTime
	)
	if err := row.Scan(
		&p.ID, &p.URL, &p.ItemID, &p.Name, &p.ImageURL, &attrs,
		&p.Watch.Stock, &p.Watch.Price, &p.Watch.Target, &p.Watch.OtherSellers, &interval, &p.Paused,
		&st.ReadAt, &st.Price.Cents, &st.Price.Currency, &availability, &st.Seller, &st.CheckedAt, &st.NextCheck,
		&st.Failures, &failingSince, &problem, &st.Error, &st.FailureAlerted,
		&st.Told.Buyable, &st.Told.Price.Cents, &st.Told.Price.Currency, &p.CreatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return p, err
		}
		return p, fmt.Errorf("store: %w", err)
	}
	if err := json.Unmarshal([]byte(attrs), &p.Attributes); err != nil {
		return p, fmt.Errorf("store: product %d: decoding attributes: %w", p.ID, err)
	}
	p.Interval = time.Duration(interval) * time.Minute
	st.Availability = shop.Availability(availability)
	st.Problem = product.Problem(problem)
	st.FailingSince = failingSince.Time
	return p, nil
}

func addObservation(ctx context.Context, tx *sql.Tx, id int64, o product.Observation) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO observations (product_id, at, price_cents, price_currency, availability) VALUES (?, ?, ?, ?, ?)`,
		id, o.At.UTC(), o.Price.Cents, o.Price.Currency, string(o.Availability),
	); err != nil {
		return fmt.Errorf("store: recording an observation of product %d: %w", id, err)
	}
	return nil
}

// update runs a statement changing the product with the given ID, and
// reports whether there was one.
func (s *Store) update(ctx context.Context, id int64, query string, args ...any) (bool, error) {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("store: product %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: product %d: %w", id, err)
	}
	return n > 0, nil
}

// inTx runs f in a transaction, which is committed when f succeeds.
func (s *Store) inTx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	defer tx.Rollback()

	if err := f(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: %w", err)
	}
	return nil
}

func minutes(d time.Duration) int {
	return int(d / time.Minute)
}

func nullTime(t time.Time) sql.NullTime {
	return sql.NullTime{Time: t.UTC(), Valid: !t.IsZero()}
}

// orEmpty returns attrs, or an empty list rather than nil, which JSON
// encodes as null.
func orEmpty(attrs []shop.Attribute) []shop.Attribute {
	if attrs == nil {
		return []shop.Attribute{}
	}
	return attrs
}
