-- 会话生命周期 + 链式哈希审计（WS3-3a）
--
-- 说明：
--   * sdwan_trace 以 (tenant_id, seq) 唯一键串行化租户内的链式追加，
--     并发写入方拿不到重复序号，链式哈希因此不会分叉；
--   * sdwan_session 与 sdwan_data_record 的表结构在 000013 已建好（含
--     idx_expires_at / idx_status），本迁移不重复建索引；
--   * 迁移执行器按分号切分语句，注释与字符串中不得出现分号。

CREATE UNIQUE INDEX uk_sdwan_trace_tenant_seq ON sdwan_trace (tenant_id, seq);
