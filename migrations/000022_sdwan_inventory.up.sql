-- 仓储管理：设备型号、仓库、库存设备、出入库流水
-- 设备唯一标识：sdwan_node / sdwan_enrollment 增加 device_id（不可变，由设备首次安装生成）

ALTER TABLE sdwan_node ADD COLUMN device_id VARCHAR(64) NOT NULL DEFAULT '' COMMENT '设备唯一标识（不可变）';
ALTER TABLE sdwan_node ADD KEY idx_sdwan_node_device (device_id);
ALTER TABLE sdwan_enrollment ADD COLUMN device_id VARCHAR(64) NOT NULL DEFAULT '' COMMENT '设备唯一标识（不可变）';
ALTER TABLE sdwan_enrollment ADD KEY idx_sdwan_enrollment_device (device_id);

CREATE TABLE IF NOT EXISTS sdwan_device_model (
  id              BIGINT UNSIGNED NOT NULL,
  tenant_id       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  code            VARCHAR(64)     NOT NULL DEFAULT '',
  name            VARCHAR(128)    NOT NULL DEFAULT '',
  vendor          VARCHAR(128)    NOT NULL DEFAULT '',
  cpu             VARCHAR(128)    NOT NULL DEFAULT '',
  memory_gb       INT             NOT NULL DEFAULT 0,
  storage_gb      INT             NOT NULL DEFAULT 0,
  ports           VARCHAR(255)    NOT NULL DEFAULT '',
  os              VARCHAR(64)     NOT NULL DEFAULT '',
  firmware        VARCHAR(64)     NOT NULL DEFAULT '',
  description     VARCHAR(512)    NOT NULL DEFAULT '',
  status          INT             NOT NULL DEFAULT 1,
  create_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  create_time     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  update_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  update_time     DATETIME        NULL,
  deleted         BIGINT          NOT NULL DEFAULT 0,
  remark          VARCHAR(500)    NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  KEY idx_model_tenant (tenant_id),
  KEY idx_model_code (code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci COMMENT='设备型号';

CREATE TABLE IF NOT EXISTS sdwan_warehouse (
  id              BIGINT UNSIGNED NOT NULL,
  tenant_id       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  code            VARCHAR(64)     NOT NULL DEFAULT '',
  name            VARCHAR(128)    NOT NULL DEFAULT '',
  location        VARCHAR(255)    NOT NULL DEFAULT '',
  contact         VARCHAR(128)    NOT NULL DEFAULT '',
  phone           VARCHAR(32)     NOT NULL DEFAULT '',
  status          INT             NOT NULL DEFAULT 1,
  create_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  create_time     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  update_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  update_time     DATETIME        NULL,
  deleted         BIGINT          NOT NULL DEFAULT 0,
  remark          VARCHAR(500)    NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  KEY idx_warehouse_tenant (tenant_id),
  KEY idx_warehouse_code (code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci COMMENT='仓库';

CREATE TABLE IF NOT EXISTS sdwan_inventory_device (
  id              BIGINT UNSIGNED NOT NULL,
  tenant_id       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  device_id       VARCHAR(64)     NOT NULL DEFAULT '',
  sn              VARCHAR(128)    NOT NULL DEFAULT '',
  model_id        BIGINT UNSIGNED NOT NULL DEFAULT 0,
  model_code      VARCHAR(64)     NOT NULL DEFAULT '',
  warehouse_id    BIGINT UNSIGNED NOT NULL DEFAULT 0,
  warehouse_code  VARCHAR(64)     NOT NULL DEFAULT '',
  status          VARCHAR(24)     NOT NULL DEFAULT 'in_stock',
  project         VARCHAR(128)    NOT NULL DEFAULT '',
  customer        VARCHAR(128)    NOT NULL DEFAULT '',
  batch_no        VARCHAR(64)     NOT NULL DEFAULT '',
  purchase_at     DATETIME        NULL,
  warranty_until  DATETIME        NULL,
  node_id         BIGINT UNSIGNED NOT NULL DEFAULT 0,
  agent_version   VARCHAR(32)     NOT NULL DEFAULT '',
  firmware        VARCHAR(64)     NOT NULL DEFAULT '',
  last_seen       DATETIME        NULL,
  remark_info     VARCHAR(512)    NOT NULL DEFAULT '',
  create_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  create_time     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  update_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  update_time     DATETIME        NULL,
  deleted         BIGINT          NOT NULL DEFAULT 0,
  remark          VARCHAR(500)    NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  UNIQUE KEY uk_inventory_device (device_id, deleted),
  KEY idx_inventory_status (status),
  KEY idx_inventory_model (model_id),
  KEY idx_inventory_warehouse (warehouse_id),
  KEY idx_inventory_project (project)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci COMMENT='设备库存台账';

CREATE TABLE IF NOT EXISTS sdwan_stock_movement (
  id              BIGINT UNSIGNED NOT NULL,
  tenant_id       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  inventory_id    BIGINT UNSIGNED NOT NULL DEFAULT 0,
  device_id       VARCHAR(64)     NOT NULL DEFAULT '',
  sn              VARCHAR(128)    NOT NULL DEFAULT '',
  kind            VARCHAR(24)     NOT NULL DEFAULT '',
  from_warehouse_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  to_warehouse_id   BIGINT UNSIGNED NOT NULL DEFAULT 0,
  project         VARCHAR(128)    NOT NULL DEFAULT '',
  operator        VARCHAR(64)     NOT NULL DEFAULT '',
  reason          VARCHAR(255)    NOT NULL DEFAULT '',
  occurred_at     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  create_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  create_time     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  update_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  update_time     DATETIME        NULL,
  deleted         BIGINT          NOT NULL DEFAULT 0,
  remark          VARCHAR(500)    NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  KEY idx_movement_tenant (tenant_id),
  KEY idx_movement_device (device_id),
  KEY idx_movement_kind (kind),
  KEY idx_movement_time (occurred_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci COMMENT='出入库流水';
