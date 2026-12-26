-- +goose Up
CREATE SCHEMA catalog;
CREATE TABLE catalog.products (
    id BIGINT PRIMARY KEY CHECK (id > 0),
    name TEXT NOT NULL CHECK (name <> ''),
    price BIGINT NOT NULL CHECK (price > 0)
);

INSERT INTO catalog.products (id, name, price) VALUES
    (1, 'Пицца', 100000),
    (2, 'Сок', 15000),
    (3, 'Салат', 35000);

-- +goose Down
DROP TABLE catalog.products;
DROP SCHEMA catalog;
