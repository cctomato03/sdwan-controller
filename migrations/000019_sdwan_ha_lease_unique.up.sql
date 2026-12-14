-- 每个区域只允许一条 HA 领导租约记录。
-- 并发抢占时两个控制器可能同时发现「无租约」并各自插入，唯一索引是最后一道防线；
-- 没有它会出现同一区域两条租约、两个主控同时写入的脑裂。
-- 租约记录只就地更新、永不软删除，因此唯一索引不会与软删除语义冲突。
ALTER TABLE sdwan_ha_lease ADD UNIQUE KEY uk_sdwan_ha_lease_region (region_id);
