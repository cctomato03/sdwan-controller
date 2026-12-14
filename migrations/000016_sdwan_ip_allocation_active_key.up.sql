-- 活跃 IP 唯一性：allocated/reserved 记录写入 "subnet_id:ip"，释放后置 NULL。
-- 唯一索引兜底多实例并发分配；历史活跃重复行会导致建索引失败，需先人工核对。
ALTER TABLE sdwan_ip_allocation ADD COLUMN active_key varchar(191) NULL;

UPDATE sdwan_ip_allocation SET active_key = CONCAT(subnet_id, ':', ip) WHERE status IN ('allocated','reserved') AND deleted = 0;

CREATE UNIQUE INDEX uk_sdwan_ip_allocation_active_key ON sdwan_ip_allocation (active_key);
