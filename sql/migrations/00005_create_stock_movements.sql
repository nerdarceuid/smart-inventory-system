-- +goose Up
CREATE TABLE stock_movements (
    id BIGINT NOT NULL AUTO_INCREMENT,
    product_id BIGINT NOT NULL,
    created_by BIGINT NOT NULL,
    movement_type ENUM('IN', 'OUT', 'ADJUSTMENT', 'VOID') NOT NULL,
    quantity_delta INT NOT NULL,
    balance_after INT NOT NULL,
    reason VARCHAR(255) NOT NULL,
    is_voided BOOLEAN NOT NULL DEFAULT FALSE,
    voided_movement_id BIGINT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (id),
    CONSTRAINT uq_stock_movements_voided UNIQUE (voided_movement_id),
    CONSTRAINT fk_stock_movements_product FOREIGN KEY (product_id) REFERENCES products (id) ON DELETE RESTRICT ON UPDATE RESTRICT,
    CONSTRAINT fk_stock_movements_user FOREIGN KEY (created_by) REFERENCES users (id) ON DELETE RESTRICT ON UPDATE RESTRICT,
    CONSTRAINT fk_stock_movements_voided FOREIGN KEY (voided_movement_id) REFERENCES stock_movements (id) ON DELETE RESTRICT ON UPDATE RESTRICT,
    CONSTRAINT chk_stock_movements_direction CHECK (
        (movement_type = 'IN' AND quantity_delta > 0)
        OR (movement_type = 'OUT' AND quantity_delta < 0)
        OR (movement_type IN ('ADJUSTMENT', 'VOID') AND quantity_delta <> 0)
    ),
    CONSTRAINT chk_stock_movements_balance_nonneg CHECK (balance_after >= 0),
    CONSTRAINT chk_stock_movements_void_ref CHECK (
        (movement_type = 'VOID' AND voided_movement_id IS NOT NULL)
        OR (movement_type <> 'VOID' AND voided_movement_id IS NULL)
    ),
    CONSTRAINT chk_stock_movements_no_void_of_void CHECK (
        NOT (movement_type = 'VOID' AND is_voided = TRUE)
    ),
    INDEX idx_stock_movements_product_created (product_id, created_at),
    INDEX idx_stock_movements_created_by (created_by),
    INDEX idx_stock_movements_created_at (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE IF EXISTS stock_movements;
