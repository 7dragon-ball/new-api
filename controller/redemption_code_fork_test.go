package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestSearchRedemptionsByExactCodeHTTP 是 [FORK] 兑换码精确筛选的 HTTP 层回归。
//
// 为什么不能只测 model：上游对不认识的查询参数是**静默忽略**的，
// 「controller 忘了读 code」这类接线错误在 model 单测里全绿、页面却表现为
// 「筛了没筛还返回整页」。这里用真实的 httptest 请求带 query string 打完整
// handler 链路：c.Query → model.SearchRedemptions → SQL → JSON 响应。
//
// 不挂 AdminAuth：权限由 router 层负责，与筛选语义无关；本用例只验证查询参数。
func TestSearchRedemptionsByExactCodeHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis := common.RedisEnabled
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled = previousRedis
	})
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
				Items []any  `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(raw, &body), "body=%s", raw)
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
