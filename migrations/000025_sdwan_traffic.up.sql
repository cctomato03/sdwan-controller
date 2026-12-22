-- 流量采集菜单与权限点（指标 38 / 40）
-- 菜单 ID 段：3140 流量采集（页面），3141~3145 按钮（新增/编辑/启停/删除/上报）。
-- 采集结果复用既有 sdwan_traffic_task / sdwan_traffic_record（见 000013 表结构）。

INSERT INTO sys_menu
  (id, parent_id, name, name_en, type, permission, path, component, icon, sort, visible, keep_alive, status, tenant_id, create_time, remark)
VALUES
  (3140, 3000, '流量采集', 'Traffic Collection', 2, 'sdwan:traffic:list', 'traffic', 'sdwan/traffic/index', 'ri:line-chart-line', 14, 1, 1, 1, 1, NOW(), '按虚拟网络维度采集 conntrack/netflow/pcap 并留存流量记录'),
  (3141, 3140, '新增任务', 'Create Task', 3, 'sdwan:traffic:create', '', '', '', 1, 1, 1, 1, 1, NOW(), ''),
  (3142, 3140, '编辑任务', 'Update Task', 3, 'sdwan:traffic:update', '', '', '', 2, 1, 1, 1, 1, NOW(), ''),
  (3143, 3140, '启停任务', 'Toggle Task', 3, 'sdwan:traffic:update', '', '', '', 3, 1, 1, 1, 1, NOW(), ''),
  (3144, 3140, '删除任务', 'Delete Task', 3, 'sdwan:traffic:delete', '', '', '', 4, 1, 1, 1, 1, NOW(), ''),
  (3145, 3140, '结果上报', 'Ingest Records', 3, 'sdwan:traffic:ingest', '', '', '', 5, 1, 1, 1, 1, NOW(), '');

INSERT IGNORE INTO sys_role_menu (role_id, menu_id) VALUES
  (1, 3140), (1, 3141), (1, 3142), (1, 3143), (1, 3144), (1, 3145);
