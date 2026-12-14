-- SDWAN CA 跨实例串行：仅 active CA 持有唯一 active_key（tenant:network:kind）。
--
-- EnsureCA 在创建 active CA 时写入该键，唯一索引保证多实例并发下只有一张 active CA，
-- 冲突方回读已有行返回。退场/轮换把状态改为 retired 时必须同时将 active_key 置 NULL。
--
-- 注意：迁移执行器按分号切分语句，注释与字符串中不得出现分号。

ALTER TABLE sdwan_ca ADD COLUMN active_key VARCHAR(191) NULL COMMENT 'active CA 唯一键 tenant:network:kind，非 active 为 NULL';

UPDATE sdwan_ca SET active_key = CONCAT(tenant_id, ':', network_id, ':', kind) WHERE status = 'active' AND deleted = 0;

CREATE UNIQUE INDEX uk_sdwan_ca_active_key ON sdwan_ca (active_key);
