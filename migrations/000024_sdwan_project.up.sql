-- 项目档案：设备出库/预留归属项目，支持按项目检索与统计
CREATE TABLE IF NOT EXISTS sdwan_project (
  id              BIGINT UNSIGNED NOT NULL,
  tenant_id       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  code            VARCHAR(64)     NOT NULL DEFAULT '',
  name            VARCHAR(128)    NOT NULL DEFAULT '',
  customer        VARCHAR(128)    NOT NULL DEFAULT '',
  owner           VARCHAR(64)     NOT NULL DEFAULT '',
  contact         VARCHAR(128)    NOT NULL DEFAULT '',
  phone           VARCHAR(32)     NOT NULL DEFAULT '',
  location        VARCHAR(255)    NOT NULL DEFAULT '',
  description     VARCHAR(512)    NOT NULL DEFAULT '',
  status          INT             NOT NULL DEFAULT 1,
  started_at      DATETIME        NULL,
  ended_at        DATETIME        NULL,
  create_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  create_time     DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  update_by       BIGINT UNSIGNED NOT NULL DEFAULT 0,
  update_time     DATETIME        NULL,
  deleted         BIGINT          NOT NULL DEFAULT 0,
  remark          VARCHAR(500)    NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  KEY idx_project_tenant (tenant_id),
  KEY idx_project_code (code),
  KEY idx_project_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci COMMENT='项目档案';

-- 库存设备与流水关联项目 ID（项目名称仍保留，用于历史留痕与兼容）
ALTER TABLE sdwan_inventory_device ADD COLUMN project_id BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '项目ID';
ALTER TABLE sdwan_inventory_device ADD KEY idx_inv_project_id (project_id);
ALTER TABLE sdwan_stock_movement ADD COLUMN project_id BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '项目ID';
ALTER TABLE sdwan_stock_movement ADD KEY idx_move_project_id (project_id);

-- 用已有自由文本项目名回填项目档案，避免历史数据丢失（同名合并）
-- 注意：MySQL 5.7 无窗口函数，这里用会话变量自增生成 ID。
SET @proj_base := (SELECT COALESCE(MAX(id), 0) FROM sdwan_project);
INSERT INTO sdwan_project (id, tenant_id, code, name, customer, status, create_time, remark)
SELECT
  (@proj_base := @proj_base + 1),
  d.tenant_id,
  CONCAT('legacy-', LEFT(MD5(d.project), 12)),
  d.project,
  d.customer,
  1,
  NOW(),
  '由历史库存项目名自动生成'
FROM (
  SELECT d.tenant_id, d.project, MAX(d.customer) AS customer
  FROM sdwan_inventory_device d
  WHERE d.project <> '' AND d.deleted = 0
  GROUP BY d.tenant_id, d.project
) d;

-- 回填库存设备/流水的 project_id
UPDATE sdwan_inventory_device d
JOIN sdwan_project p ON p.tenant_id = d.tenant_id AND p.name = d.project AND p.deleted = 0
SET d.project_id = p.id
WHERE d.project <> '' AND d.project_id = 0;

UPDATE sdwan_stock_movement m
JOIN sdwan_project p ON p.tenant_id = m.tenant_id AND p.name = m.project AND p.deleted = 0
SET m.project_id = p.id
WHERE m.project <> '' AND m.project_id = 0;

-- 菜单：设备项目（位于 SDWAN 分组下，紧随设备型号）
INSERT INTO sys_menu (id, parent_id, name, name_en, type, permission, path, component, icon, sort, visible, keep_alive, status, tenant_id, create_time, remark)
VALUES
  (3130, 3000, '项目档案', 'Projects', 2, 'sdwan:project:list', 'project', 'sdwan/project/index', 'ri:projector-line', 13, 1, 1, 1, 1, NOW(), '项目档案、客户与负责人'),
  (3131, 3130, '新增项目', 'Create Project', 3, 'sdwan:project:create', '', '', '', 1, 1, 1, 1, 1, NOW(), ''),
  (3132, 3130, '编辑项目', 'Update Project', 3, 'sdwan:project:update', '', '', '', 2, 1, 1, 1, 1, NOW(), ''),
  (3133, 3130, '删除项目', 'Delete Project', 3, 'sdwan:project:delete', '', '', '', 3, 1, 1, 1, 1, NOW(), '');