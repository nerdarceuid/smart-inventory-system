-- +goose Up
CREATE TABLE locations (
    id BIGINT NOT NULL AUTO_INCREMENT,
    code VARCHAR(50) NOT NULL,
    name VARCHAR(255) NOT NULL,
    zone VARCHAR(100) NOT NULL,
    PRIMARY KEY (id),
    CONSTRAINT uq_locations_code UNIQUE (code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE IF EXISTS locations;
