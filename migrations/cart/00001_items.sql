-- +goose Up
CREATE SCHEMA cart;
CREATE TABLE cart.items (
    user_id TEXT NOT NULL CHECK (user_id <> ''),
    product_id BIGINT NOT NULL CHECK (product_id > 0),
    quantity INTEGER NOT NULL CHECK (quantity > 0),
    PRIMARY KEY (user_id, product_id)
);

-- +goose Down
DROP TABLE cart.items;
DROP SCHEMA cart;
