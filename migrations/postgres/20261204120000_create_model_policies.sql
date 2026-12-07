-- +goose Up
-- [FORK] 模型策略（白名单 / 黑名单）三张表 + 一条默认策略。
--
-- 与 department 表同一机制：判定完全在网关侧，表用内嵌 goose 迁移建，不进 AutoMigrate。
-- 不建外键：models 是软删表，department 也不设外键，删对象后在快照编译期剔除。
-- 幂等：IF NOT EXISTS；本功能尚未上过任何环境，后续改结构直接改本文件。

CREATE TABLE IF NOT EXISTS model_policies (
  id            serial PRIMARY KEY,
  name          varchar(30) NOT NULL,
  description   varchar(80) NOT NULL DEFAULT '',
  effect        varchar(16) NOT NULL,
  enabled       boolean     NOT NULL DEFAULT true,
  target_all    boolean     NOT NULL DEFAULT false,
  -- 默认策略标记：不可删、不可停用，只允许改效果与模型范围。
  is_default    boolean     NOT NULL DEFAULT false,
  -- 模型范围「全部模型」：动态包含 models 表全部精确行，与关联行取并集。
  all_models    boolean     NOT NULL DEFAULT false,
  created_by    int         NOT NULL DEFAULT 0,
  updated_by    int         NOT NULL DEFAULT 0,
  created_at    bigint      NOT NULL DEFAULT 0,
  updated_at    bigint      NOT NULL DEFAULT 0
);

-- 策略名称全局唯一。
CREATE UNIQUE INDEX IF NOT EXISTS uk_model_policy_name ON model_policies (name);

-- 部分唯一索引：全局只允许一条默认策略。
CREATE UNIQUE INDEX IF NOT EXISTS uk_model_policy_default
  ON model_policies (is_default) WHERE is_default;

CREATE TABLE IF NOT EXISTS model_policy_models (
  policy_id int NOT NULL,
  model_id  int NOT NULL,
  PRIMARY KEY (policy_id, model_id)
);

CREATE TABLE IF NOT EXISTS model_policy_targets (
  policy_id    int        NOT NULL,
  subject_type varchar(8) NOT NULL,
  subject_id   int        NOT NULL,
  PRIMARY KEY (policy_id, subject_type, subject_id)
);

-- 初始默认策略：全部模型对全部成员可用，与改动前的开箱行为等价。
-- all_models 必须显式写 true：列默认值是 false，而「全部模型」正是靠它表达；
-- 漏掉会让默认范围变成空集合，非管理员对每个模型都判无权。
-- ON CONFLICT DO NOTHING：只对默认策略那行的部分唯一索引生效，重复执行不会撞索引。
INSERT INTO model_policies
  (name, description, effect, enabled, target_all, is_default, all_models, created_by, updated_by, created_at, updated_at)
VALUES
  ('默认策略', '对所有成员兜底生效的默认可用模型范围', 'allow', true, true, true, true, 0, 0,
   extract(epoch from now())::bigint, extract(epoch from now())::bigint)
ON CONFLICT DO NOTHING;

-- +goose Down
-- 不回滚：删表会连带丢掉管理员配好的策略。
