CREATE TABLE order_ratings (
    id          BIGSERIAL PRIMARY KEY,
    order_id    BIGINT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    rating_type VARCHAR(255) NOT NULL
                CHECK (rating_type IN ('customer', 'kitchen', 'rider')),
    rating      SMALLINT NOT NULL
                CHECK (rating >= 0 AND rating <= 255),
    feedback    TEXT NULL,
    rated_by    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NULL DEFAULT NOW(),

    UNIQUE (order_id, rating_type, rated_by)
);

CREATE INDEX order_ratings_order_id_index ON order_ratings (order_id);
CREATE INDEX order_ratings_rating_type_index ON order_ratings (rating_type);
CREATE INDEX order_ratings_rated_by_index ON order_ratings (rated_by);
