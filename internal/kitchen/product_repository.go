package kitchen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const productSelectColumns = `
	p.id, p.kitchen_id, p.name, p.slug, p.description, p.price::text,
	p.image_1_url, p.image_2_url, p.image_3_url,
	p.is_available, p.is_pickup_available, p.is_delivery_available,
	p.created_at, p.updated_at`

const productReturningColumns = `
	id, kitchen_id, name, slug, description, price::text,
	image_1_url, image_2_url, image_3_url,
	is_available, is_pickup_available, is_delivery_available,
	created_at, updated_at`

type ProductListParams struct {
	Page    int
	PerPage int
}

type CreateProductParams struct {
	KitchenID           int64
	Name                string
	Description         *string
	Price               string
	Image1URL           *string
	Image2URL           *string
	Image3URL           *string
	IsAvailable         bool
	IsPickupAvailable   bool
	IsDeliveryAvailable bool
	MenuIDs             []int64
}

type UpdateProductParams struct {
	Name                *string
	Description         NullableField[string]
	Price               *string
	Image1URL           NullableField[string]
	Image2URL           NullableField[string]
	Image3URL           NullableField[string]
	IsAvailable         *bool
	IsPickupAvailable   *bool
	IsDeliveryAvailable *bool
	MenuIDsSet          bool
	MenuIDs             []int64
}

func (r *Repository) ListMenuProducts(ctx context.Context, kitchenSlug, menuSlug string, params ProductListParams) ([]*Product, int64, error) {
	k, err := r.findKitchenBySlug(ctx, r.db, kitchenSlug)
	if err != nil {
		return nil, 0, err
	}

	var menuID int64
	err = r.db.QueryRow(ctx, `SELECT id FROM menus WHERE kitchen_id = $1 AND slug = $2`, k.ID, menuSlug).Scan(&menuID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, ErrMenuNotFound
	}
	if err != nil {
		return nil, 0, fmt.Errorf("find menu for products: %w", err)
	}

	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)

	var total int64
	if err := r.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM products p
		JOIN menu_product mp ON mp.product_id = p.id
		WHERE mp.menu_id = $1 AND p.kitchen_id = $2`,
		menuID, k.ID,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count menu products: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*Product{}, total, nil
	}

	rows, err := r.db.Query(ctx, `
		SELECT `+productSelectColumns+`
		FROM products p
		JOIN menu_product mp ON mp.product_id = p.id
		WHERE mp.menu_id = $1 AND p.kitchen_id = $2
		ORDER BY p.id DESC
		LIMIT $3 OFFSET $4`,
		menuID, k.ID, perPage, offset,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list menu products: %w", err)
	}
	defer rows.Close()

	products := make([]*Product, 0, perPage)
	for rows.Next() {
		p, err := scanProduct(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan product: %w", err)
		}
		products = append(products, p)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list menu products rows: %w", err)
	}

	return products, total, nil
}

func (r *Repository) CreateProduct(ctx context.Context, params CreateProductParams) (*Product, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create product tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var kitchenExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM kitchens WHERE id = $1)`, params.KitchenID).Scan(&kitchenExists); err != nil {
		return nil, fmt.Errorf("check kitchen exists: %w", err)
	}
	if !kitchenExists {
		return nil, ErrNotFound
	}

	menuIDs := deduplicateIDs(params.MenuIDs)
	if err := verifyKitchenMenus(ctx, tx, params.KitchenID, menuIDs); err != nil {
		return nil, err
	}

	slug, err := nextProductSlug(ctx, tx, params.KitchenID, Slugify(params.Name))
	if err != nil {
		return nil, err
	}

	p, err := scanProduct(tx.QueryRow(ctx, `
		INSERT INTO products (
			kitchen_id, name, slug, description, price,
			image_1_url, image_2_url, image_3_url,
			is_available, is_pickup_available, is_delivery_available
		)
		VALUES ($1, $2, $3, $4, $5::numeric, $6, $7, $8, $9, $10, $11)
		RETURNING `+productReturningColumns,
		params.KitchenID, params.Name, slug, params.Description, params.Price,
		params.Image1URL, params.Image2URL, params.Image3URL,
		params.IsAvailable, params.IsPickupAvailable, params.IsDeliveryAvailable,
	))
	if err != nil {
		return nil, fmt.Errorf("create product: %w", err)
	}

	if len(menuIDs) > 0 {
		if err := syncProductMenus(ctx, tx, p.ID, menuIDs); err != nil {
			return nil, err
		}
	}

	menus, err := loadProductMenus(ctx, tx, p.ID)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create product tx: %w", err)
	}

	p.Menus = &menus
	return p, nil
}

func (r *Repository) UpdateProduct(ctx context.Context, kitchenSlug, productSlug string, params UpdateProductParams) (*Product, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update product tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	k, err := r.findKitchenBySlug(ctx, tx, kitchenSlug)
	if err != nil {
		return nil, err
	}

	existing, err := scanProduct(tx.QueryRow(ctx, `
		SELECT `+productReturningColumns+`
		FROM products
		WHERE kitchen_id = $1 AND slug = $2`,
		k.ID, productSlug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrProductNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find product for update: %w", err)
	}

	var menuIDs []int64
	if params.MenuIDsSet {
		menuIDs = deduplicateIDs(params.MenuIDs)
		if err := verifyKitchenMenus(ctx, tx, k.ID, menuIDs); err != nil {
			return nil, err
		}
	}

	setClauses, args := buildProductUpdateClauses(params)
	updated := existing
	if len(setClauses) > 0 {
		setClauses = append(setClauses, "updated_at = NOW()")
		args = append(args, existing.ID, k.ID)
		idPlaceholder := len(args) - 1
		kitchenPlaceholder := len(args)

		query := fmt.Sprintf(
			`UPDATE products SET %s WHERE id = $%d AND kitchen_id = $%d RETURNING %s`,
			strings.Join(setClauses, ", "),
			idPlaceholder,
			kitchenPlaceholder,
			productReturningColumns,
		)

		updated, err = scanProduct(tx.QueryRow(ctx, query, args...))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProductNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("update product: %w", err)
		}
	}

	if params.MenuIDsSet {
		if err := syncProductMenus(ctx, tx, updated.ID, menuIDs); err != nil {
			return nil, err
		}
	}

	menus, err := loadProductMenus(ctx, tx, updated.ID)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update product tx: %w", err)
	}

	updated.Menus = &menus
	return updated, nil
}

func (r *Repository) DeleteProduct(ctx context.Context, kitchenSlug, productSlug string) error {
	k, err := r.findKitchenBySlug(ctx, r.db, kitchenSlug)
	if err != nil {
		return err
	}

	tag, err := r.db.Exec(ctx, `DELETE FROM products WHERE kitchen_id = $1 AND slug = $2`, k.ID, productSlug)
	if err != nil {
		return fmt.Errorf("delete product: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrProductNotFound
	}

	return nil
}

func verifyKitchenMenus(ctx context.Context, q queryRower, kitchenID int64, menuIDs []int64) error {
	if len(menuIDs) == 0 {
		return nil
	}

	var matched int64
	if err := q.QueryRow(ctx,
		`SELECT COUNT(*) FROM menus WHERE kitchen_id = $1 AND id = ANY($2)`,
		kitchenID, menuIDs,
	).Scan(&matched); err != nil {
		return fmt.Errorf("verify kitchen menus: %w", err)
	}
	if matched != int64(len(menuIDs)) {
		return ErrInvalidMenus
	}

	return nil
}

func syncProductMenus(ctx context.Context, tx pgx.Tx, productID int64, menuIDs []int64) error {
	if _, err := tx.Exec(ctx, `DELETE FROM menu_product WHERE product_id = $1`, productID); err != nil {
		return fmt.Errorf("clear product menus: %w", err)
	}
	for _, menuID := range menuIDs {
		if _, err := tx.Exec(ctx,
			`INSERT INTO menu_product (menu_id, product_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
			menuID, productID,
		); err != nil {
			return fmt.Errorf("attach product menu: %w", err)
		}
	}
	return nil
}

func loadProductMenus(ctx context.Context, tx pgx.Tx, productID int64) ([]Menu, error) {
	rows, err := tx.Query(ctx, `
		SELECT m.id, m.kitchen_id, m.name, m.slug, m.description, m.is_active, m.created_at, m.updated_at
		FROM menus m
		JOIN menu_product mp ON mp.menu_id = m.id
		WHERE mp.product_id = $1
		ORDER BY m.id ASC`,
		productID,
	)
	if err != nil {
		return nil, fmt.Errorf("load product menus: %w", err)
	}
	defer rows.Close()

	menus := []Menu{}
	for rows.Next() {
		m, err := scanMenu(rows)
		if err != nil {
			return nil, fmt.Errorf("scan product menu: %w", err)
		}
		menus = append(menus, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load product menus rows: %w", err)
	}

	return menus, nil
}

func nextProductSlug(ctx context.Context, q queryRower, kitchenID int64, base string) (string, error) {
	for attempt := 1; attempt <= maxSlugAttempts; attempt++ {
		slug := candidateSlug(base, attempt)
		var exists bool
		if err := q.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM products WHERE kitchen_id = $1 AND slug = $2)`,
			kitchenID, slug,
		).Scan(&exists); err != nil {
			return "", fmt.Errorf("check product slug: %w", err)
		}
		if !exists {
			return slug, nil
		}
	}
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano()), nil
}

func deduplicateIDs(ids []int64) []int64 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	return unique
}

func buildProductUpdateClauses(params UpdateProductParams) ([]string, []any) {
	setClauses := make([]string, 0, 10)
	args := make([]any, 0, 11)

	add := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	addNumeric := func(column string, value string) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d::numeric", column, len(args)))
	}

	if params.Name != nil {
		add("name", *params.Name)
	}
	if params.Description.Set {
		add("description", params.Description.Value)
	}
	if params.Price != nil {
		addNumeric("price", *params.Price)
	}
	if params.Image1URL.Set {
		add("image_1_url", params.Image1URL.Value)
	}
	if params.Image2URL.Set {
		add("image_2_url", params.Image2URL.Value)
	}
	if params.Image3URL.Set {
		add("image_3_url", params.Image3URL.Value)
	}
	if params.IsAvailable != nil {
		add("is_available", *params.IsAvailable)
	}
	if params.IsPickupAvailable != nil {
		add("is_pickup_available", *params.IsPickupAvailable)
	}
	if params.IsDeliveryAvailable != nil {
		add("is_delivery_available", *params.IsDeliveryAvailable)
	}

	return setClauses, args
}

func scanProduct(row pgx.Row) (*Product, error) {
	var p Product
	err := row.Scan(
		&p.ID, &p.KitchenID, &p.Name, &p.Slug, &p.Description, &p.Price,
		&p.Image1URL, &p.Image2URL, &p.Image3URL,
		&p.IsAvailable, &p.IsPickupAvailable, &p.IsDeliveryAvailable,
		&p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &p, nil
}
