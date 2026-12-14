-- SDWAN 细粒度权限点：入网令牌与配置编译/回执。
--
-- 背景：入网令牌原先复用 sdwan:node:* 权限，配置编译复用 sdwan:node:query，
-- 配置回执复用 sdwan:node:update。这会把「能看节点」直接放大成「能签发入网令牌」，
-- 不符合最小权限。此处补齐独立权限点，路由改用新权限码。
--
-- 菜单 ID 段沿用 000014：节点按钮 303x、配置按钮 306x。
-- 兼容性：新权限点授予「当前已拥有对应父级权限」的角色，避免升级后既有角色突然失权。

INSERT IGNORE INTO sys_menu
  (id, parent_id, name, name_en, type, permission, path, component, icon, sort, visible, keep_alive, status, tenant_id, create_time, remark)
VALUES
  -- 入网令牌（挂在节点管理下）
  (3037, 3030, '查看入网令牌',  'List Enrollment Tokens',  3, 'sdwan:token:list',    '', '', '', 7, 0, 1, 1, 1, NOW(), ''),
  (3038, 3030, '创建入网令牌',  'Create Enrollment Token', 3, 'sdwan:token:create',  '', '', '', 8, 0, 1, 1, 1, NOW(), '生成零接触入网令牌'),
  (3039, 3030, '吊销入网令牌',  'Revoke Enrollment Token', 3, 'sdwan:token:delete',  '', '', '', 9, 0, 1, 1, 1, NOW(), ''),

  -- 配置编译 / 回执（挂在配置下发下）
  (3062, 3060, '编译配置',      'Compile Config',          3, 'sdwan:config:compile', '', '', '', 2, 0, 1, 1, 1, NOW(), '预览节点 Nebula 配置'),
  (3063, 3060, '配置回执',      'Ack Config Delivery',     3, 'sdwan:config:ack',     '', '', '', 3, 0, 1, 1, 1, NOW(), '节点确认配置生效');

-- 默认授予超级管理员角色 1。
INSERT IGNORE INTO sys_role_menu (role_id, menu_id) VALUES
  (1, 3037), (1, 3038), (1, 3039), (1, 3062), (1, 3063);

-- 平滑升级：已拥有节点管理或配置下发菜单的其它角色，同步获得对应新权限。
INSERT IGNORE INTO sys_role_menu (role_id, menu_id)
  SELECT DISTINCT rm.role_id, 3037 FROM sys_role_menu rm WHERE rm.menu_id = 3030;
INSERT IGNORE INTO sys_role_menu (role_id, menu_id)
  SELECT DISTINCT rm.role_id, 3038 FROM sys_role_menu rm WHERE rm.menu_id = 3030;
INSERT IGNORE INTO sys_role_menu (role_id, menu_id)
  SELECT DISTINCT rm.role_id, 3039 FROM sys_role_menu rm WHERE rm.menu_id = 3030;
INSERT IGNORE INTO sys_role_menu (role_id, menu_id)
  SELECT DISTINCT rm.role_id, 3062 FROM sys_role_menu rm WHERE rm.menu_id = 3060;
INSERT IGNORE INTO sys_role_menu (role_id, menu_id)
  SELECT DISTINCT rm.role_id, 3063 FROM sys_role_menu rm WHERE rm.menu_id = 3060;
