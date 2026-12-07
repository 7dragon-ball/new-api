package model

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/migrations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 三张策略表由内嵌 goose 迁移建，与 department 表同一机制。
// 钉住：建表语句齐全、无外键、默认策略列与初始行齐全。
func TestModelPolicyMigrationCreatesTables(t *testing.T) {
	entry, err := fs.ReadFile(migrations.Postgres, "20261204120000_create_model_policies.sql")
	require.NoError(t, err, "策略表迁移必须保留在 migrations/postgres 下")

	sql := string(entry)
	up := strings.Split(sql, "-- +goose Down")[0]
	for _, table := range []string{"model_policies", "model_policy_models", "model_policy_targets"} {
		assert.Contains(t, up, "CREATE TABLE IF NOT EXISTS "+table,
			"%s 必须以 IF NOT EXISTS 建表", table)
	}
	assert.Contains(t, up, "uk_model_policy_name", "策略名唯一索引")
	assert.Contains(t, up, "PRIMARY KEY (policy_id, model_id)")
	assert.Contains(t, up, "PRIMARY KEY (policy_id, subject_type, subject_id)")
	assert.NotContains(t, strings.ToUpper(up), "REFERENCES", "不建外键")

	// 默认策略：列 + 只允许一行的部分唯一索引 + 初始行
	assert.Contains(t, up, "is_default", "默认策略标记列")
	assert.Contains(t, up, "CREATE UNIQUE INDEX IF NOT EXISTS uk_model_policy_default")
	assert.Contains(t, up, "WHERE is_default", "部分唯一索引：全局只允许一条默认策略")
	assert.Contains(t, up, "target_all", "初始默认策略必须是全部成员")
	assert.Regexp(t, `INSERT INTO model_policies[^;]*'allow'`, up, "初始默认策略效果固定为 allow")
}

// 生产建表只走迁移：AutoMigrate 清单里不能再出现这三张表。
func TestModelPolicyTablesNotInAutoMigrate(t *testing.T) {
	main, err := os.ReadFile(filepath.Join("..", "model", "main.go"))
	require.NoError(t, err)
	assert.NotContains(t, string(main), "ModelPolicyTables()...",
		"策略表不并入 AutoMigrate，交给 goose 迁移")
}
