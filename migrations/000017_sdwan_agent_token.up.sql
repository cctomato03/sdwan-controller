-- Agent 长期访问令牌 + 入网一次性领取标记（WS2-2a）
--
-- 说明：
--   * sdwan_node_token 只保存令牌的 SHA-256 哈希与前后各 4 位提示，明文仅在
--     领取/轮换响应中出现一次；
--   * claimed_at / claimed_ip 记录入网凭据的一次性领取，用于防重复领取与审计，
--     stage 仍保持 ready；
--   * 迁移执行器按分号切分语句，注释与字符串中不得出现分号。

CREATE TABLE IF NOT EXISTS sdwan_node_token (
  id           BIGINT UNSIGNED NOT NULL COMMENT '主键（雪花 ID）',
  tenant_id    BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '租户 ID',
  node_id      BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '节点 ID',
  name         VARCHAR(128)    NOT NULL DEFAULT '' COMMENT '令牌名称',
  token_hash   VARCHAR(128)    NOT NULL DEFAULT '' COMMENT '令牌 SHA-256 哈希',
  token_hint   VARCHAR(32)     NOT NULL DEFAULT '' COMMENT '令牌前后各 4 位提示',
  status       VARCHAR(16)     NOT NULL DEFAULT 'active' COMMENT '状态：active/revoked',
  expires_at   DATETIME        NULL COMMENT '过期时间',
  last_used_at DATETIME        NULL COMMENT '最近使用时间',
  revoked_at   DATETIME        NULL COMMENT '吊销时间',
  create_by    BIGINT UNSIGNED NOT NULL DEFAULT 0,
  create_time  DATETIME        NOT NULL DEFAULT CURRENT_TIMESTAMP,
  update_by    BIGINT UNSIGNED NOT NULL DEFAULT 0,
  update_time  DATETIME        NULL,
  deleted      BIGINT          NOT NULL DEFAULT 0 COMMENT '软删除时间戳（0 未删除）',
  remark       VARCHAR(500)    NOT NULL DEFAULT '',
  PRIMARY KEY (id),
  UNIQUE KEY uk_sdwan_node_token_hash (token_hash),
  KEY idx_tenant_id (tenant_id),
  KEY idx_node_id (node_id),
  KEY idx_status (status),
  KEY idx_expires_at (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci COMMENT='SDWAN Agent 访问令牌';

ALTER TABLE sdwan_enrollment ADD COLUMN claimed_at DATETIME NULL COMMENT '凭据领取时间';

ALTER TABLE sdwan_enrollment ADD COLUMN claimed_ip VARCHAR(64) NOT NULL DEFAULT '' COMMENT '凭据领取客户端 IP';
