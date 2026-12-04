package setting

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// All returns all settings as a key-value map.
func (r *Repository) All(ctx context.Context) (map[string]string, error) {
	return queryAll(ctx, r.db)
}

// SetValues upserts all provided key-value pairs in a single transaction and returns all settings.
func (r *Repository) SetValues(ctx context.Context, values map[string]string) (map[string]string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin setting update tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	const upsertQuery = `
		INSERT INTO settings (key, value, created_at, updated_at)
		VALUES ($1, $2, NOW(), NOW())
		ON CONFLICT (key) DO UPDATE
		SET value = EXCLUDED.value, updated_at = NOW()`

	for _, key := range slices.Sorted(maps.Keys(values)) {
		if _, err := tx.Exec(ctx, upsertQuery, key, values[key]); err != nil {
			return nil, fmt.Errorf("upsert setting %q: %w", key, err)
		}
	}

	settings, err := queryAll(ctx, tx)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit setting update tx: %w", err)
	}

	return settings, nil
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func queryAll(ctx context.Context, q querier) (map[string]string, error) {
	rows, err := q.Query(ctx, `SELECT key, value FROM settings ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list settings: %w", err)
	}
	defer rows.Close()

	settings := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("scan setting: %w", err)
		}
		settings[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list settings rows: %w", err)
	}

	return settings, nil
}
