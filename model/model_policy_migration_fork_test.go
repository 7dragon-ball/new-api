package model

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	assert.NotContains(t, string(main), "&ModelPolicy{}",
		"策略表不并入 AutoMigrate，交给 goose 迁移")
}

// 初始默认策略必须是「全部模型 + 允许」。all_models 的列默认值是 false，
// 漏写就让默认范围变成空集合：非管理员对每个模型都判无权（升级即全量 403）。
func TestModelPolicySeedIsAllModels(t *testing.T) {
	entry, err := fs.ReadFile(migrations.Postgres, "20261204120000_create_model_policies.sql")
	require.NoError(t, err)
	up := strings.Split(string(entry), "-- +goose Down")[0]

	start := strings.Index(up, "INSERT INTO model_policies")
	require.GreaterOrEqual(t, start, 0, "迁移必须自带初始默认策略")
	insert := up[start:]
	insert = insert[:strings.Index(insert, "ON CONFLICT")]

	// 列名清单与值清单按位置对齐，才能确认 all_models 那一列写的是 true。
	columns := strings.Split(insert[strings.Index(insert, "(")+1:strings.Index(insert, ")")], ",")
	valuesText := insert[strings.Index(insert, "VALUES"):]
	valuesText = valuesText[:strings.LastIndex(valuesText, ")")]
	valuesText = valuesText[strings.Index(valuesText, "(")+1:]
	values := strings.Split(valuesText, ",")
	require.Len(t, values, len(columns), "INSERT 的列数与值数必须一致")

	idx := slices.IndexFunc(columns, func(c string) bool { return strings.TrimSpace(c) == "all_models" })
	require.GreaterOrEqual(t, idx, 0, "初始默认策略必须显式列出 all_models")
	assert.Equal(t, "true", strings.TrimSpace(values[idx]),
		"初始默认策略必须是「全部模型」，否则默认范围为空、非管理员对全部模型 403")
}
