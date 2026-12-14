-- 开放 SDWAN 菜单显示：仅调整 SDWAN 目录及子菜单的 visible 字段
UPDATE sys_menu SET visible = 1 WHERE id IN (3000, 3010, 3020, 3030, 3040, 3050, 3060, 3070, 3080, 3090);
