package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSearchRedemptionsByExactCodeHTTP 是 [FORK] 兑换码精确筛选的 HTTP 层回归。
//
// 为什么不能只测 model：上游对不认识的查询参数是**静默忽略**的，
// 「controller 忘了读 code」这类接线错误在 model 单测里全绿、页面却表现为
// 「筛了没筛还返回整页」。这里用真实的 httptest 请求带 query string 打完整
// handler 链路：c.Query → model.SearchRedemptions → SQL → JSON 响应。
//
// 不挂 AdminAuth：权限由 router 层负责，与筛选语义无关；本用例只验证查询参数。
//
// 走 model.InitDB() 而不是直接替换 model.DB：WHERE 用的是 commonKeyCol（保留字列 dialect 引号），
// 它由 initCol() 在 InitDB 里赋值，绕过去会拼出空列名。
func TestSearchRedemptionsByExactCodeHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousCache, previousRedis, previousSQLite := common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled, common.SQLitePath
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousType, previousLogType)
		common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled = previousMaster, previousCache, previousRedis
		common.SQLitePath = previousSQLite
	})
	t.Setenv("SQL_DSN", "")
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode, common.MemoryCacheEnabled, common.RedisEnabled = false, false, false
	common.SQLitePath = filepath.Join(t.TempDir(), "redemption.db")
	require.NoError(t, model.InitDB())
	db := model.DB
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Redemption{}))

	const (
		codeAlpha = "a0000000000000000000000000000001"
		codeBeta  = "00000000000000000000000000000002"
	)
	require.NoError(t, db.Create(&[]model.Redemption{
		{Name: "alpha-active", Key: codeAlpha, Quota: 100, Status: common.RedemptionCodeStatusEnabled},
		{Name: "beta-used", Key: codeBeta, Quota: 100, Status: common.RedemptionCodeStatusUsed},
	}).Error)

	router := gin.New()
	router.GET("/api/redemption/search", SearchRedemptions)
	// 起真实本地 HTTP 服务，用 http.Get 发真请求（不是内存 recorder）：
	// query string 的编码、gin 的参数解析都在真实链路上跑一遍。
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	request := func(rawQuery string) (int, []any, float64) {
		t.Helper()
		resp, err := http.Get(server.URL + "/api/redemption/search?" + rawQuery)
		require.NoError(t, err)
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)

		var body struct {
			Success bool   `json:"success"`
			Message string `json:"message"`
			Data    struct {
				Total float64 `json:"total"`
				Items []any   `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(raw, &body), "body=%s", raw)
		require.True(t, body.Success, "message=%s", body.Message)
		return resp.StatusCode, body.Data.Items, body.Data.Total
	}

	q := func(code string) string {
		v := url.Values{"p": {"1"}, "page_size": {"10"}}
		if code != "" {
			v.Set("code", code)
		}
		return v.Encode()
	}

	t.Run("input a complete code returns exactly that one row", func(t *testing.T) {
		status, items, total := request(q(codeAlpha))
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, float64(1), total)
		require.Len(t, items, 1)
		row, ok := items[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, codeAlpha, row["key"])
		assert.Equal(t, "alpha-active", row["name"])
	})

	t.Run("uppercase and surrounding spaces still find the same row", func(t *testing.T) {
		_, items, total := request(q("  " + strings.ToUpper(codeAlpha) + "  "))
		assert.Equal(t, float64(1), total)
		require.Len(t, items, 1)
		assert.Equal(t, codeAlpha, items[0].(map[string]any)["key"])
	})

	t.Run("a partial code is not a fuzzy match", func(t *testing.T) {
		_, items, total := request(q(codeAlpha[:12]))
		assert.Equal(t, float64(0), total)
		assert.Empty(t, items)
	})

	t.Run("an unknown code returns an empty page, not the whole list", func(t *testing.T) {
		_, items, total := request(q("ffffffffffffffffffffffffffffffff"))
		assert.Equal(t, float64(0), total)
		assert.Empty(t, items)
	})

	t.Run("code and status intersect", func(t *testing.T) {
		raw := q(codeAlpha) + "&status=3" // codeAlpha is enabled, so no match
		_, items, total := request(raw)
		assert.Equal(t, float64(0), total)
		assert.Empty(t, items)
	})

	t.Run("code and keyword intersect", func(t *testing.T) {
		_, items, total := request(q(codeAlpha) + "&keyword=alpha")
		assert.Equal(t, float64(1), total)
		require.Len(t, items, 1)
		assert.Equal(t, codeAlpha, items[0].(map[string]any)["key"])
	})

	t.Run("no code keeps the original unfiltered list", func(t *testing.T) {
		_, items, total := request(q(""))
		assert.Equal(t, float64(2), total)
		assert.Len(t, items, 2)
	})
}
