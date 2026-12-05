package database

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

func TestEmbeddedMigrationsAreValidPairs(t *testing.T) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("expected embedded migrations, found none")
	}

	ups := map[string]bool{}
	downs := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		data, err := fs.ReadFile(migrationsFS, "migrations/"+name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.TrimSpace(string(data)) == "" {
			t.Fatalf("migration %s is empty", name)
		}

		switch {
		case strings.HasSuffix(name, ".up.sql"):
			ups[strings.TrimSuffix(name, ".up.sql")] = true
		case strings.HasSuffix(name, ".down.sql"):
			downs[strings.TrimSuffix(name, ".down.sql")] = true
		default:
			t.Fatalf("unexpected file in migrations dir: %s", name)
		}
	}

	for base := range ups {
		if !downs[base] {
			t.Errorf("missing down migration for %s", base)
		}
	}
	for base := range downs {
		if !ups[base] {
			t.Errorf("missing up migration for %s", base)
		}
	}

	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("iofs.New: %v", err)
	}
	defer src.Close()

	v, err := src.First()
	if err != nil {
		t.Fatalf("src.First: %v", err)
	}
	count := 1
	for {
		next, err := src.Next(v)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			t.Fatalf("src.Next(%d): %v", v, err)
		}
		if next != v+1 {
			t.Fatalf("non-sequential migration version: %d followed by %d", v, next)
		}
		v = next
		count++
	}
	if count != len(ups) {
		t.Fatalf("iofs loaded %d migrations, want %d", count, len(ups))
	}
}

func TestMigrationsUpDownUp(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping migration integration test")
	}

	const testSchema = "migration_test"

	ctx := context.Background()
	pool, err := Connect(ctx, databaseURL)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer pool.Close()

	// Run inside an isolated schema so parallel package tests (e.g. internal/http/router)
	// sharing TEST_DATABASE_URL never race with Up/Down DDL on public.
	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS `+testSchema+` CASCADE`); err != nil {
		t.Fatalf("drop test schema: %v", err)
	}
	if _, err := pool.Exec(ctx, `CREATE SCHEMA `+testSchema); err != nil {
		t.Fatalf("create test schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS `+testSchema+` CASCADE`)
	})

	scopedURL, err := withSearchPath(databaseURL, testSchema)
	if err != nil {
		t.Fatalf("withSearchPath: %v", err)
	}

	m, err := NewMigrator(scopedURL)
	if err != nil {
		t.Fatalf("NewMigrator: %v", err)
	}
	defer m.Close()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("initial migrate up: %v", err)
	}
	if err := m.Down(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		t.Fatalf("migrate down: %v", err)
	}
	if err := m.Up(); err != nil {
		t.Fatalf("second migrate up: %v", err)
	}

	rows, err := pool.Query(ctx, `
		SELECT tablename
		FROM pg_tables
		WHERE schemaname = $1
	`, testSchema)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan tablename: %v", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("tables rows: %v", err)
	}

	expected := []string{
		"users",
		"password_reset_tokens",
		"sessions",
		"personal_access_tokens",
		"kitchens",
		"menus",
		"products",
		"menu_product",
		"user_addresses",
		"orders",
		"order_items",
		"order_delivery_infos",
		"order_payment_infos",
		"order_ratings",
		"settings",
		"audits",
		"transactions",
		"password_reset_otps",
		"password_reset_sessions",
		"email_verification_otps",
		"kitchen_kyb_submissions",
	}
	for _, want := range expected {
		if !slices.Contains(tables, want) {
			t.Errorf("expected table %q to exist after migrations; got %v", want, tables)
		}
	}
}

func withSearchPath(databaseURL, schema string) (string, error) {
	u, err := url.Parse(databaseURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}
