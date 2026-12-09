-- +goose Up
-- [FORK] 手机号不再唯一：删掉 users 上的部分唯一索引 `uk_users_phone`。
--
-- 必须单独写一条：AutoMigrate 只建索引、从不删索引，`model/user.go` 去掉 `uniqueIndex` tag
-- 对存量库无效 —— 不显式 DROP，重复号码仍撞 23505，而 PHONE_TAKEN 已删，客户端会拿到 500。
-- 放 goose 安全：本语句不引用表名，空库上也是空操作（IF EXISTS）。
-- 回滚风险：旧镜像 AutoMigrate 会重建该索引，届时若有重复号码则启动失败，回滚前先清重号。
DROP INDEX IF EXISTS uk_users_phone;

-- +goose Down
-- 不回滚：已有重复号码的库上重建唯一索引必然失败。真要回滚，先清重号再人工执行：
--   CREATE UNIQUE INDEX IF NOT EXISTS uk_users_phone ON users (phone) WHERE phone IS NOT NULL;
