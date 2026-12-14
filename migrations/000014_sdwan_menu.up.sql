-- SDWAN 控制面菜单与权限点
-- 说明：前端页面尚未实现，所有菜单暂设 visible = 0（不显示在侧边栏），
-- 但权限码会通过 sys_menu.permission 进入用户权限集，供 middleware.Perm 使用。
-- 菜单 ID 段：3000+，目录 3000，子菜单 30x0，按钮 30x1+。

INSERT IGNORE INTO sys_menu
  (id, parent_id, name, name_en, type, permission, path, component, icon, sort, visible, keep_alive, status, tenant_id, create_time, remark)
VALUES
  (3000, 0,    'SDWAN',        'SDWAN',            1, '',                        '/sdwan',  'Layout', 'ri:global-line', 21, 0, 1, 1, 1, NOW(), 'SDWAN 控制面'),

  -- 虚拟网络 -------------------------------------------------------------
  (3010, 3000, '虚拟网络',      'Virtual Networks', 2, 'sdwan:network:list',      'network', 'sdwan/network/index', 'ri:node-tree',   1, 0, 1, 1, 1, NOW(), '虚拟网络与 CA 生命周期'),
  (3011, 3010, '创建网络',      'Create Network',   3, 'sdwan:network:create',    '', '', '', 1, 0, 1, 1, 1, NOW(), ''),
  (3012, 3010, '编辑网络',      'Update Network',   3, 'sdwan:network:update',    '', '', '', 2, 0, 1, 1, 1, NOW(), ''),
  (3013, 3010, '删除网络',      'Delete Network',   3, 'sdwan:network:delete',    '', '', '', 3, 0, 1, 1, 1, NOW(), ''),
  (3014, 3010, '网络详情',      'Network Detail',   3, 'sdwan:network:query',     '', '', '', 4, 0, 1, 1, 1, NOW(), ''),

  -- 子网 -----------------------------------------------------------------
  (3020, 3000, '子网管理',      'Subnets',          2, 'sdwan:subnet:list',       'subnet',  'sdwan/subnet/index',  'ri:git-branch-line', 2, 0, 1, 1, 1, NOW(), '子网与地址池'),
  (3021, 3020, '创建子网',      'Create Subnet',    3, 'sdwan:subnet:create',     '', '', '', 1, 0, 1, 1, 1, NOW(), ''),
  (3022, 3020, '编辑子网',      'Update Subnet',    3, 'sdwan:subnet:update',     '', '', '', 2, 0, 1, 1, 1, NOW(), ''),
  (3023, 3020, '删除子网',      'Delete Subnet',    3, 'sdwan:subnet:delete',     '', '', '', 3, 0, 1, 1, 1, NOW(), ''),

  -- 节点 -----------------------------------------------------------------
  (3030, 3000, '节点管理',      'Nodes',            2, 'sdwan:node:list',         'node',    'sdwan/node/index',    'ri:server-line', 3, 0, 1, 1, 1, NOW(), '节点准入与状态'),
  (3031, 3030, '节点准入',      'Admit Node',       3, 'sdwan:node:create',       '', '', '', 1, 0, 1, 1, 1, NOW(), '生成入网令牌'),
  (3032, 3030, '编辑节点',      'Update Node',      3, 'sdwan:node:update',       '', '', '', 2, 0, 1, 1, 1, NOW(), ''),
  (3033, 3030, '删除节点',      'Delete Node',      3, 'sdwan:node:delete',       '', '', '', 3, 0, 1, 1, 1, NOW(), ''),
  (3034, 3030, '审批节点',      'Approve Node',     3, 'sdwan:node:approve',      '', '', '', 4, 0, 1, 1, 1, NOW(), ''),
  (3035, 3030, '阻断节点',      'Block Node',       3, 'sdwan:node:block',        '', '', '', 5, 0, 1, 1, 1, NOW(), ''),
  (3036, 3030, '节点详情',      'Node Detail',      3, 'sdwan:node:query',        '', '', '', 6, 0, 1, 1, 1, NOW(), ''),

  -- 证书 -----------------------------------------------------------------
  (3040, 3000, '证书管理',      'Certificates',     2, 'sdwan:cert:list',         'cert',    'sdwan/cert/index',    'ri:shield-check-line', 4, 0, 1, 1, 1, NOW(), '证书签发与吊销'),
  (3041, 3040, '签发证书',      'Issue Certificate', 3, 'sdwan:cert:issue',       '', '', '', 1, 0, 1, 1, 1, NOW(), ''),
  (3042, 3040, '续期证书',      'Renew Certificate', 3, 'sdwan:cert:renew',       '', '', '', 2, 0, 1, 1, 1, NOW(), ''),
  (3043, 3040, '吊销证书',      'Revoke Certificate', 3, 'sdwan:cert:revoke',     '', '', '', 3, 0, 1, 1, 1, NOW(), ''),

  -- 策略 -----------------------------------------------------------------
  (3050, 3000, '访问策略',      'Policies',         2, 'sdwan:policy:list',       'policy',  'sdwan/policy/index',  'ri:route-line', 5, 0, 1, 1, 1, NOW(), 'ACL 与策略编译'),
  (3051, 3050, '创建策略',      'Create Policy',    3, 'sdwan:policy:create',     '', '', '', 1, 0, 1, 1, 1, NOW(), ''),
  (3052, 3050, '编辑策略',      'Update Policy',    3, 'sdwan:policy:update',     '', '', '', 2, 0, 1, 1, 1, NOW(), ''),
  (3053, 3050, '删除策略',      'Delete Policy',    3, 'sdwan:policy:delete',     '', '', '', 3, 0, 1, 1, 1, NOW(), ''),

  -- 配置下发 -------------------------------------------------------------
  (3060, 3000, '配置下发',      'Config Delivery',  2, 'sdwan:config:list',       'config',  'sdwan/config/index',  'ri:download-cloud-line', 6, 0, 1, 1, 1, NOW(), 'Nebula 配置生成与下发记录'),
  (3061, 3060, '触发下发',      'Deliver Config',   3, 'sdwan:config:deliver',    '', '', '', 1, 0, 1, 1, 1, NOW(), ''),

  -- 会话 -----------------------------------------------------------------
  (3070, 3000, '会话管理',      'Sessions',         2, 'sdwan:session:list',      'session', 'sdwan/session/index', 'ri:link', 7, 0, 1, 1, 1, NOW(), '会话生命周期与链路追踪'),
  (3071, 3070, '断开会话',      'Kick Session',     3, 'sdwan:session:kick',      '', '', '', 1, 0, 1, 1, 1, NOW(), ''),
  (3072, 3070, '会话追踪',      'Session Trace',    3, 'sdwan:session:trace',     '', '', '', 2, 0, 1, 1, 1, NOW(), ''),

  -- 审计 -----------------------------------------------------------------
  (3080, 3000, '数据审计',      'Audit Records',    2, 'sdwan:audit:list',        'audit',   'sdwan/audit/index',   'ri:file-shield-2-line', 8, 0, 1, 1, 1, NOW(), '链式哈希审计记录'),
  (3081, 3080, '校验完整性',    'Verify Audit',     3, 'sdwan:audit:verify',      '', '', '', 1, 0, 1, 1, 1, NOW(), ''),

  -- 多级控制器 / HA -------------------------------------------------------
  (3090, 3000, '多级与高可用',  'Controllers and HA', 2, 'sdwan:ha:list',         'ha',      'sdwan/ha/index',      'ri:cloud-line', 9, 0, 1, 1, 1, NOW(), '控制器对等与租约'),
  (3091, 3090, '编辑配置',      'Update HA',        3, 'sdwan:ha:update',         '', '', '', 1, 0, 1, 1, 1, NOW(), '');

INSERT IGNORE INTO sys_role_menu (role_id, menu_id) VALUES
  (1, 3000), (1, 3010), (1, 3011), (1, 3012), (1, 3013), (1, 3014),
  (1, 3020), (1, 3021), (1, 3022), (1, 3023),
  (1, 3030), (1, 3031), (1, 3032), (1, 3033), (1, 3034), (1, 3035), (1, 3036),
  (1, 3040), (1, 3041), (1, 3042), (1, 3043),
  (1, 3050), (1, 3051), (1, 3052), (1, 3053),
  (1, 3060), (1, 3061),
  (1, 3070), (1, 3071), (1, 3072),
  (1, 3080), (1, 3081),
  (1, 3090), (1, 3091);