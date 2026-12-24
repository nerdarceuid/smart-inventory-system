-- +goose Up
CREATE TABLE products (
    id BIGINT NOT NULL AUTO_INCREMENT,
    sku VARCHAR(100) NOT NULL,
    name VARCHAR(255) NOT NULL,
    category VARCHAR(100) NOT NULL,
    supplier_id BIGINT NOT NULL,
    location_id BIGINT NOT NULL,
    current_qty INT NOT NULL DEFAULT 0,
    reorder_point INT NOT NULL DEFAULT 0,
    lead_time_days INT NOT NULL DEFAULT 7,
    unit_cost DECIMAL(12, 2) NOT NULL DEFAULT 0.00,
    selling_price DECIMAL(12, 2) NOT NULL DEFAULT 0.00,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    CONSTRAINT uq_products_sku UNIQUE (sku),
    CONSTRAINT fk_products_supplier FOREIGN KEY (supplier_id) REFERENCES suppliers (id) ON DELETE RESTRICT ON UPDATE RESTRICT,
    CONSTRAINT fk_products_location FOREIGN KEY (location_id) REFERENCES locations (id) ON DELETE RESTRICT ON UPDATE RESTRICT,
    CONSTRAINT chk_products_current_qty CHECK (current_qty >= 0),
    CONSTRAINT chk_products_reorder_point CHECK (reorder_point >= 0),
    CONSTRAINT chk_products_lead_time CHECK (lead_time_days >= 0),
    CONSTRAINT chk_products_unit_cost CHECK (unit_cost >= 0.00),
    CONSTRAINT chk_products_selling_price CHECK (selling_price >= 0.00),
    INDEX idx_products_location_supplier (location_id, supplier_id),
    INDEX idx_products_supplier (supplier_id),
    INDEX idx_products_category (category)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE IF EXISTS products;
