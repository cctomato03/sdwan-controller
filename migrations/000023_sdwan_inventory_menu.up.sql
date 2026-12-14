-- 设备仓储菜单与权限点（设备库存 / 型号 / 仓库）
-- 菜单 ID 段：3100 库存、3110 型号、3120 仓库；按钮 31x1+。

INSERT IGNORE INTO sys_menu
  (id, parent_id, name, name_en, type, permission, path, component, icon, sort, visible, keep_alive, status, tenant_id, create_time, remark)
VALUES
  (3100, 3000, '设备库存', 'Device Inventory', 2, 'sdwan:inventory:list', 'inventory', 'sdwan/inventory/index', 'ri:archive-line', 10, 1, 1, 1, 1, NOW(), '设备台账、出入库、项目归属'),
  (3101, 3100, '设备入库', 'Inbound', 3, 'sdwan:inventory:create', '', '', '', 1, 1, 1, 1, 1, NOW(), ''),
  (3102, 3100, '设备出库', 'Outbound', 3, 'sdwan:inventory:update', '', '', '', 2, 1, 1, 1, 1, NOW(), ''),
  (3103, 3100, '调拨', 'Transfer', 3, 'sdwan:inventory:move', '', '', '', 3, 1, 1, 1, 1, NOW(), ''),
  (3104, 3100, '删除', 'Delete', 3, 'sdwan:inventory:delete', '', '', '', 4, 1, 1, 1, 1, NOW(), ''),

  (3110, 3000, '设备型号', 'Device Models', 2, 'sdwan:model:list', 'inventory-model', 'sdwan/model/index', 'ri:cup-line', 11, 1, 1, 1, 1, NOW(), '硬件型号与规格'),
  (3111, 3110, '新增型号', 'Create Model', 3, 'sdwan:model:create', '', '', '', 1, 1, 1, 1, 1, NOW(), ''),
  (3112, 3110, '编辑型号', 'Update Model', 3, 'sdwan:model:update', '', '', '', 2, 1, 1, 1, 1, NOW(), ''),
  (3113, 3110, '删除型号', 'Delete Model', 3, 'sdwan:model:delete', '', '', '', 3, 1, 1, 1, 1, NOW(), ''),

  (3120, 3000, '仓库管理', 'Warehouses', 2, 'sdwan:warehouse:list', 'warehouse', 'sdwan/warehouse/index', 'ri:building-line', 12, 1, 1, 1, 1, NOW(), '仓库、库位与出入库流水'),
  (3121, 3120, '新增仓库', 'Create Warehouse', 3, 'sdwan:warehouse:create', '', '', '', 1, 1, 1, 1, 1, NOW(), ''),
  (3122, 3120, '编辑仓库', 'Update Warehouse', 3, 'sdwan:warehouse:update', '', '', '', 2, 1, 1, 1, 1, NOW(), ''),
  (3123, 3120, '删除仓库', 'Delete Warehouse', 3, 'sdwan:warehouse:delete', '', '', '', 3, 1, 1, 1, 1, NOW(), '');

INSERT IGNORE INTO sys_role_menu (role_id, menu_id) VALUES
  (1, 3100), (1, 3101), (1, 3102), (1, 3103), (1, 3104),
  (1, 3110), (1, 3111), (1, 3112), (1, 3113),
  (1, 3120), (1, 3121), (1, 3122), (1, 3123);
