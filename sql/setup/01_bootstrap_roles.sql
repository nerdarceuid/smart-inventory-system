-- Step 1: Bootstrap Least-Privilege MySQL Roles (Run as root/DBA BEFORE Goose migrations)
-- IMPORTANT: Replace placeholder passwords before running outside local development,
-- and restrict '%' to '127.0.0.1' or the specific application subnet (e.g. '172.20.%') in production.

CREATE DATABASE IF NOT EXISTS smart_inventory
    CHARACTER SET utf8mb4
    COLLATE utf8mb4_unicode_ci;

-- 1. Schema migration account (used strictly by Goose CLI; never by cmd/server or cmd/worker)
CREATE USER IF NOT EXISTS 'inv_migrator'@'%' IDENTIFIED BY 'migratordevpass';
REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'inv_migrator'@'%';

-- Escape '_' as '\_' so MySQL does not treat '_' as a single-character schema wildcard
GRANT CREATE, ALTER, INDEX, DROP, REFERENCES,
      SELECT, INSERT, UPDATE, DELETE
ON `smart\_inventory`.* TO 'inv_migrator'@'%';

-- 2. Runtime application account (used by cmd/server and cmd/worker)
CREATE USER IF NOT EXISTS 'inv_app'@'%' IDENTIFIED BY 'devpass';

-- Strip ALL existing grants (including Docker MYSQL_USER's automatic GRANT ALL ON `smart\_inventory`.*)
REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'inv_app'@'%';

FLUSH PRIVILEGES;
