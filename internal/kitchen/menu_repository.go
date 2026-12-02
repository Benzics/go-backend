package kitchen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const menuColumns = `id, kitchen_id, name, slug, description, is_active, created_at, updated_at`

type CreateMenuParams struct {
	Name        string
	Description *string
	IsActive    bool
}

type UpdateMenuParams struct {
	Name        *string
	Description NullableField[string]
	IsActive    *bool
}

func (r *Repository) ListMenus(ctx context.Context, kitchenSlug string) ([]*Menu, error) {
	k, err := r.findKitchenBySlug(ctx, r.db, kitchenSlug)
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Query(ctx, `
		SELECT `+menuColumns+`
		FROM menus
		WHERE kitchen_id = $1
		ORDER BY id ASC`,
		k.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("list kitchen menus: %w", err)
	}
	defer rows.Close()

	menus := []*Menu{}
	for rows.Next() {
		m, err := scanMenu(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kitchen menu: %w", err)
		}
		menus = append(menus, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list kitchen menus rows: %w", err)
	}

	return menus, nil
}

func (r *Repository) CreateMenu(ctx context.Context, kitchenSlug string, params CreateMenuParams) (*Menu, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create menu tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	k, err := r.findKitchenBySlug(ctx, tx, kitchenSlug)
	if err != nil {
		return nil, err
	}

	slug, err := nextMenuSlug(ctx, tx, k.ID, Slugify(params.Name))
	if err != nil {
		return nil, err
	}

	m, err := scanMenu(tx.QueryRow(ctx, `
		INSERT INTO menus (kitchen_id, name, slug, description, is_active)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING `+menuColumns,
		k.ID, params.Name, slug, params.Description, params.IsActive,
	))
	if err != nil {
		return nil, fmt.Errorf("create menu: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create menu tx: %w", err)
	}

	return m, nil
}

// FindMenuBySlug returns a menu scoped to the given kitchen with kitchen and products loaded.
func (r *Repository) FindMenuBySlug(ctx context.Context, kitchenSlug, menuSlug string) (*Menu, error) {
	k, err := r.findKitchenBySlug(ctx, r.db, kitchenSlug)
	if err != nil {
		return nil, err
	}

	m, err := scanMenu(r.db.QueryRow(ctx, `
		SELECT `+menuColumns+`
		FROM menus
		WHERE kitchen_id = $1 AND slug = $2`,
		k.ID, menuSlug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMenuNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find menu by slug: %w", err)
	}

	products, err := r.loadProductsForMenu(ctx, k.ID, m.ID)
	if err != nil {
		return nil, err
	}
	m.Kitchen = k
	m.Products = &products

	return m, nil
}

func (r *Repository) UpdateMenu(ctx context.Context, kitchenSlug, menuSlug string, params UpdateMenuParams) (*Menu, error) {
	k, err := r.findKitchenBySlug(ctx, r.db, kitchenSlug)
	if err != nil {
		return nil, err
	}

	existing, err := scanMenu(r.db.QueryRow(ctx, `
		SELECT `+menuColumns+`
		FROM menus
		WHERE kitchen_id = $1 AND slug = $2`,
		k.ID, menuSlug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMenuNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find menu for update: %w", err)
	}

	setClauses, args := buildMenuUpdateClauses(params)
	updated := existing
	if len(setClauses) > 0 {
		setClauses = append(setClauses, "updated_at = NOW()")
		args = append(args, existing.ID, k.ID)
		idPlaceholder := len(args) - 1
		kitchenPlaceholder := len(args)

		query := fmt.Sprintf(
			`UPDATE menus SET %s WHERE id = $%d AND kitchen_id = $%d RETURNING %s`,
			strings.Join(setClauses, ", "),
			idPlaceholder,
			kitchenPlaceholder,
			menuColumns,
		)

		updated, err = scanMenu(r.db.QueryRow(ctx, query, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMenuNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("update menu: %w", err)
		}
	}

	products, err := r.loadProductsForMenu(ctx, k.ID, updated.ID)
	if err != nil {
		return nil, err
	}
	updated.Kitchen = k
	updated.Products = &products

	return updated, nil
}

func (r *Repository) DeleteMenu(ctx context.Context, kitchenSlug, menuSlug string) error {
	k, err := r.findKitchenBySlug(ctx, r.db, kitchenSlug)
	if err != nil {
		return err
	}

	tag, err := r.db.Exec(ctx, `DELETE FROM menus WHERE kitchen_id = $1 AND slug = $2`, k.ID, menuSlug)
	if err != nil {
		return fmt.Errorf("delete menu: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrMenuNotFound
	}

	return nil
}

func (r *Repository) loadProductsForMenu(ctx context.Context, kitchenID, menuID int64) ([]Product, error) {
	rows, err := r.db.Query(ctx, `
		SELECT `+productSelectColumns+`
		FROM products p
		JOIN menu_product mp ON mp.product_id = p.id
		WHERE mp.menu_id = $1 AND p.kitchen_id = $2
		ORDER BY p.id DESC`,
		menuID, kitchenID,
	)
	if err != nil {
		return nil, fmt.Errorf("load menu products: %w", err)
	}
	defer rows.Close()

	products := []Product{}
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, fmt.Errorf("scan menu product: %w", err)
		}
		products = append(products, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load menu products rows: %w", err)
	}

	return products, nil
}

func nextMenuSlug(ctx context.Context, q queryRower, kitchenID int64, base string) (string, error) {
	for attempt := 1; attempt <= maxSlugAttempts; attempt++ {
		slug := candidateSlug(base, attempt)
		var exists bool
		if err := q.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM menus WHERE kitchen_id = $1 AND slug = $2)`,
			kitchenID, slug,
		).Scan(&exists); err != nil {
			return "", fmt.Errorf("check menu slug: %w", err)
		}
		if !exists {
			return slug, nil
		}
	}
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano()), nil
}

func buildMenuUpdateClauses(params UpdateMenuParams) ([]string, []any) {
	setClauses := make([]string, 0, 4)
	args := make([]any, 0, 5)

	add := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}

	if params.Name != nil {
		add("name", *params.Name)
	}
	if params.Description.Set {
		add("description", params.Description.Value)
	}
	if params.IsActive != nil {
		add("is_active", *params.IsActive)
	}

	return setClauses, args
}

func scanMenu(row pgx.Row) (*Menu, error) {
	var m Menu
	err := row.Scan(
		&m.ID, &m.KitchenID, &m.Name, &m.Slug, &m.Description, &m.IsActive, &m.CreatedAt, &m.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &m, nil
}
