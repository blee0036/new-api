package controller

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// callLogHandler runs a log handler as the given user and returns the JSON
// lines of the response.
func callLogHandler(t *testing.T, handler gin.HandlerFunc, userId int, role int, query string) []map[string]any {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log?"+query, nil)
	ctx.Set("id", userId)
	ctx.Set("role", role)
	handler(ctx)
	var lines []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(recorder.Body.String()), "\n") {
		var value map[string]any
		require.NoError(t, common.UnmarshalJsonStr(line, &value))
		lines = append(lines, value)
	}
	return lines
}

func exportedRequestIds(lines []map[string]any) []any {
	ids := make([]any, 0, len(lines))
	for _, line := range lines[:len(lines)-1] {
		ids = append(ids, line["request_id"])
	}
	return ids
}

// seedExportLogs stores logs of two users: three in the last hour and one
// from 400 days ago.
func seedExportLogs(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, now int64) {
	t.Helper()
	require.NoError(t, mainDB.Create(&model.Channel{Id: 9, Name: "primary"}).Error)
	logs := []model.Log{
		{UserId: 1, Username: "alice", CreatedAt: now - 3600, Type: model.LogTypeConsume, ModelName: "gpt-a", ChannelId: 9, Quota: 10, RequestId: "a-1", Other: `{"admin_info":{"use_channel":["9"]}}`},
		{UserId: 2, Username: "bob", CreatedAt: now - 1800, Type: model.LogTypeConsume, ModelName: "gpt-b", ChannelId: 9, Quota: 20, RequestId: "b-1"},
		{UserId: 1, Username: "alice", CreatedAt: now - 60, Type: model.LogTypeError, ModelName: "gpt-a", RequestId: "a-2"},
		{UserId: 1, Username: "alice", CreatedAt: now - 400*24*3600, Type: model.LogTypeConsume, ModelName: "gpt-a", RequestId: "a-old"},
	}
	for i := range logs {
		require.NoError(t, logDB.Create(&logs[i]).Error)
	}
}

func useLogExportDatabases(t *testing.T, mainDB *gorm.DB, logDB *gorm.DB, mainType common.DatabaseType, logType common.DatabaseType) {
	t.Helper()
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousRedis, previousMemory := common.RedisEnabled, common.MemoryCacheEnabled
	model.DB, model.LOG_DB = mainDB, logDB
	common.SetDatabaseTypes(mainType, logType)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		common.RedisEnabled, common.MemoryCacheEnabled = previousRedis, previousMemory
	})
}

func TestLogExportDatabaseMatrix(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previousMaster })
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
		{"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, isolatedDSN := newAuditTestDatabase(t, tc.kind, dsn)
			mainDB, mainType := db, tc.typ
			if tc.kind == "clickhouse" {
				mainDB, _ = newAuditTestDatabase(t, "sqlite", "")
				mainType = common.DatabaseTypeSQLite
			}
			useLogExportDatabases(t, mainDB, db, mainType, tc.typ)
			require.NoError(t, mainDB.AutoMigrate(&model.Channel{}))
			if tc.kind == "sqlite" {
				previousPath := common.SQLitePath
				t.Cleanup(func() { common.SQLitePath = previousPath })
				common.SQLitePath, isolatedDSN = isolatedDSN, "local"
			}
			t.Setenv("LOG_SQL_DSN", isolatedDSN)
			require.NoError(t, model.InitLogDB())
			pool, err := model.LOG_DB.DB()
			require.NoError(t, err)
			t.Cleanup(func() { _ = pool.Close() })
			versionSQL := "SELECT version()"
			if tc.kind == "sqlite" {
				versionSQL = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, model.LOG_DB.Raw(versionSQL).Scan(&version).Error)
			t.Logf("log database: %s %s", tc.kind, version)
			now := time.Now().Unix()
			seedExportLogs(t, mainDB, model.LOG_DB, now)
			query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now+3600)

			listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, query)[0]
			require.Equal(t, true, listed["success"])
			assert.EqualValues(t, 1, listed["data"].(map[string]any)["total"])
			listed = callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query+"&username=alice")[0]
			require.Equal(t, true, listed["success"])
			assert.EqualValues(t, 2, listed["data"].(map[string]any)["total"])

			own := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, query)
			require.Len(t, own, 2)
			assert.Equal(t, []any{"a-1"}, exportedRequestIds(own))
			assert.Equal(t, map[string]any{"success": true, "message": "", "data": map[string]any{"count": float64(1)}}, own[1])
			assert.Equal(t, float64(1), own[0]["id"], "user exports carry list positions, not row ids")
			assert.Empty(t, own[0]["channel_name"])
			assert.NotContains(t, own[0]["other"], "admin_info")

			errorQuery := query + "&type=" + fmt.Sprint(model.LogTypeError)
			listed = callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, errorQuery)[0]
			require.Equal(t, true, listed["success"])
			assert.Zero(t, listed["data"].(map[string]any)["total"])
			ownErrors := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, errorQuery)
			require.Len(t, ownErrors, 1)
			assert.Equal(t, map[string]any{"success": true, "message": "", "data": map[string]any{"count": float64(0)}}, ownErrors[0])

			all := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, query+"&model_name=gpt-%25")
			require.Len(t, all, 4)
			assert.Equal(t, []any{"a-2", "b-1", "a-1"}, exportedRequestIds(all))
			assert.Equal(t, "primary", all[2]["channel_name"])
			assert.Contains(t, all[2]["other"], "admin_info")
			assert.Equal(t, true, all[3]["success"])

			t.Run("usage statistics", verifyLogStatsUserScope)

			t.Run("monthly billing", verifyMonthlyBilling)

			t.Run("database outage", func(t *testing.T) {
				verifyDatabaseOutageResponses(t, query)
			})
		})
	}
}

func verifyLogStatsUserScope(t *testing.T) {
	const username = "usage%"
	now := time.Now().Unix()
	logs := []model.Log{
		{UserId: 41, Username: "before-rename", Type: model.LogTypeConsume, CreatedAt: now - 300, Quota: 11},
		{UserId: 41, Username: username, Type: model.LogTypeConsume, CreatedAt: now, Quota: 2, PromptTokens: 3, CompletionTokens: 4},
		{UserId: 42, Username: "usage-team", Type: model.LogTypeConsume, CreatedAt: now - 300, Quota: 23},
		{UserId: 42, Username: "usage-team", Type: model.LogTypeConsume, CreatedAt: now, Quota: 5, PromptTokens: 8, CompletionTokens: 2},
	}
	require.NoError(t, model.LOG_DB.Create(&logs).Error)

	selfStat := func(c *gin.Context) {
		c.Set("username", username)
		GetLogsSelfStat(c)
	}
	historical := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-600, now-120)
	own := callLogHandler(t, selfStat, 41, common.RoleCommonUser, historical)[0]
	require.Equal(t, true, own["success"])
	assert.Equal(t, map[string]any{"quota": 11.0, "rpm": 1.0, "tpm": 7.0}, own["data"])

	missingID := callLogHandler(t, selfStat, 0, common.RoleCommonUser, "")[0]
	assert.Equal(t, false, missingID["success"])

	admin := callLogHandler(t, GetLogsStat, 3, common.RoleAdminUser, "username=usage%25")[0]
	require.Equal(t, true, admin["success"])
	assert.Equal(t, map[string]any{"quota": 30.0, "rpm": 2.0, "tpm": 17.0}, admin["data"])
}

// verifyMonthlyBilling checks the billing of February 2024, a leap month, in
// UTC+8: days split at local midnight, refunds subtracted on the day they are
// made, and the contacts of soft- and hard-deleted users.
func verifyMonthlyBilling(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.User{}))
	quotaPerUnit := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = quotaPerUnit })
	common.QuotaPerUnit = 500_000
	location := time.FixedZone("UTC+8", 8*60*60)
	february := time.Date(2024, time.February, 1, 0, 0, 0, 0, location)
	at := func(month time.Month, day, hour, minute, second int) int64 {
		return time.Date(2024, month, day, hour, minute, second, 0, location).Unix()
	}
	users := []model.User{
		{Id: 101, Username: "alice", Email: "alice@example.com", Password: "placeholder", AffCode: "alice", AuthVersion: 1},
		{Id: 102, Username: "bob", Email: "bob@example.com", Password: "placeholder", AffCode: "bob", AuthVersion: 1},
		{Id: 103, Username: "carol", Email: "carol@example.com", Password: "placeholder", AffCode: "carol", AuthVersion: 1},
		{Id: 104, Username: "dave", Email: "dave@example.com", Password: "placeholder", AffCode: "dave", AuthVersion: 1},
	}
	require.NoError(t, model.DB.Create(&users).Error)
	require.NoError(t, model.DB.Delete(&model.User{}, 102).Error)
	// 500000 quota is 1 USD.
	logs := []model.Log{
		{UserId: 101, Username: "alice", Type: model.LogTypeConsume, CreatedAt: at(time.February, 1, 0, 0, 0), Quota: 1_000_000},
		{UserId: 101, Username: "alice", Type: model.LogTypeConsume, CreatedAt: at(time.February, 1, 23, 59, 59), Quota: 250_000},
		{UserId: 101, Username: "alice", Type: model.LogTypeRefund, CreatedAt: at(time.February, 29, 12, 0, 0), Quota: 100_000},
		{UserId: 101, Username: "alice", Type: model.LogTypeConsume, CreatedAt: at(time.February, 29, 23, 59, 59), Quota: 500_000},
		{UserId: 102, Username: "bob", Type: model.LogTypeConsume, CreatedAt: at(time.February, 10, 8, 0, 0), Quota: 1_650_000},
		// A refund on the day of its charge cancels it.
		{UserId: 103, Username: "carol", Type: model.LogTypeConsume, CreatedAt: at(time.February, 5, 10, 0, 0), Quota: 300_000},
		{UserId: 103, Username: "carol", Type: model.LogTypeRefund, CreatedAt: at(time.February, 5, 18, 0, 0), Quota: 300_000},
		// The refund of a January charge.
		{UserId: 104, Username: "dave", Type: model.LogTypeRefund, CreatedAt: at(time.February, 3, 9, 0, 0), Quota: 50_000},
		// A hard-deleted user keeps the name the logs recorded.
		{UserId: 105, Username: "erin", Type: model.LogTypeConsume, CreatedAt: at(time.February, 15, 12, 0, 0), Quota: 1},
		// Outside the month, or not a charge.
		{UserId: 101, Username: "alice", Type: model.LogTypeConsume, CreatedAt: at(time.January, 31, 23, 59, 59), Quota: 999},
		{UserId: 101, Username: "alice", Type: model.LogTypeConsume, CreatedAt: at(time.March, 1, 0, 0, 0), Quota: 999},
		{UserId: 101, Username: "alice", Type: model.LogTypeError, CreatedAt: at(time.February, 2, 12, 0, 0), Quota: 777},
		{UserId: 101, Username: "alice", Type: model.LogTypeTopup, CreatedAt: at(time.February, 2, 12, 0, 0), Quota: 888},
	}
	require.NoError(t, model.LOG_DB.Create(&logs).Error)

	billing, err := service.GetMonthlyBilling(t.Context(), february)
	require.NoError(t, err)
	assert.Equal(t, &service.MonthlyBilling{
		Month:     "2024-02",
		Currency:  "USD",
		StartDate: "2024-02-01",
		EndDate:   "2024-02-29",
		TotalCost: 6.500002,
		Users: []service.MonthlyBillingUser{
			{UserId: 101, Username: "alice", Email: "alice@example.com", TotalCost: 3.3, Daily: []service.MonthlyBillingDailyCost{{Date: "2024-02-01", Cost: 2.5}, {Date: "2024-02-29", Cost: 0.8}}},
			{UserId: 102, Username: "bob", Email: "bob@example.com", TotalCost: 3.3, Daily: []service.MonthlyBillingDailyCost{{Date: "2024-02-10", Cost: 3.3}}},
			{UserId: 105, Username: "erin", TotalCost: 0.000002, Daily: []service.MonthlyBillingDailyCost{{Date: "2024-02-15", Cost: 0.000002}}},
			{UserId: 104, Username: "dave", Email: "dave@example.com", TotalCost: -0.1, Daily: []service.MonthlyBillingDailyCost{{Date: "2024-02-03", Cost: -0.1}}},
		},
	}, billing)

	empty := callLogHandler(t, GetMonthlyBilling, 1, common.RoleRootUser, "month=2023-06")[0]
	assert.Equal(t, map[string]any{"success": true, "message": "", "data": map[string]any{
		"month": "2023-06", "currency": "USD", "start_date": "", "end_date": "", "total_cost": 0.0, "users": []any{},
	}}, empty)

	for _, month := range []string{"", "2024-2", "2024-13", "2024-00", "2024-02-01", "24-02", " 2024-02"} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/usage/monthly-billing?month="+url.QueryEscape(month), nil)
		GetMonthlyBilling(ctx)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, month)
		assert.Contains(t, recorder.Body.String(), `"code":"INVALID_MONTH"`, month)
	}

	// The quota per unit is an administrator setting that accepts 0.
	common.QuotaPerUnit = 0
	_, err = service.GetMonthlyBilling(t.Context(), february)
	assert.ErrorContains(t, err, "the quota per unit must be a positive number")
}

// Return the same transport error a driver reports during an outage, including
// for the raw Rows path used by Scan. The other pool operations stay available.
type unavailableQueryPool struct {
	gorm.ConnPool
	cause error
}

func (p unavailableQueryPool) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, p.cause
}

func verifyDatabaseOutageResponses(t *testing.T, query string) {
	t.Helper()
	mainDB, logDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = mainDB, logDB })
	outage := &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(10, 23, 47, 81), Port: 5900}, Err: os.ErrDeadlineExceeded}
	unavailable := logDB.Session(&gorm.Session{Context: t.Context()})
	unavailable.Statement.ConnPool = unavailableQueryPool{unavailable.Statement.ConnPool, outage}

	const message = "Database error, please contact the administrator"
	want := map[string]any{"success": false, "message": message, "message_key": message}
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		model.DB = unavailable
		// The log query succeeds, then reading the channel names fails.
		assert.Equal(t, want, callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query)[0])
		assert.Equal(t, want, callLogHandler(t, GetUserQuotaDates, 1, common.RoleCommonUser, query)[0])
		assert.Equal(t, want, callLogHandler(t, GetDashboardPerfMetricsSummary, 3, common.RoleAdminUser, query)[0])
	}
	model.DB, model.LOG_DB = mainDB, unavailable
	assert.Equal(t, want, callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, query)[0])
	const billingFailure = "Failed to query statistics"
	assert.Equal(t, map[string]any{"success": false, "message": billingFailure, "message_key": billingFailure},
		callLogHandler(t, GetMonthlyBilling, 3, common.RoleAdminUser, "month=2024-02")[0])
	invalid := callLogHandler(t, GetAllLogs, 3, common.RoleAdminUser, "model_name=%25%25")[0]
	assert.Equal(t, "The search pattern cannot contain consecutive % wildcards", invalid["message_key"])

	var count int
	err := unavailable.Raw("SELECT 1").Scan(&count).Error
	require.ErrorIs(t, err, outage)
	assert.EqualError(t, err, message)
}

func TestLogExportRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.QuotaData{}))
	now := time.Now().Unix()
	seedExportLogs(t, db, db, now)
	logSetting := operation_setting.GetLogSetting()
	previousSetting := *logSetting
	t.Cleanup(func() { *logSetting = previousSetting })
	recent := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-2*24*3600, now)
	tooLong := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-366*24*3600, now)

	t.Run("time range", func(t *testing.T) {
		rejected := callLogHandler(t, ExportAllLogs, 3, common.RoleAdminUser, tooLong)
		require.Len(t, rejected, 1)
		assert.Equal(t, false, rejected[0]["success"])
		assert.Equal(t, "The time range cannot exceed {{days}} days", rejected[0]["message_key"])
		assert.Equal(t, map[string]any{"days": float64(365)}, rejected[0]["message_params"])

		assert.Equal(t, false, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, false, callLogHandler(t, GetLogsSelfStat, 1, common.RoleCommonUser, tooLong)[0]["success"])
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 3, common.RoleAdminUser, tooLong)[0]["success"], "administrators search their own logs without a limit")

		// The dashboard follows the same range instead of its old one-month limit.
		fortyDays := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now-40*24*3600, now)
		for _, handler := range []gin.HandlerFunc{GetUserQuotaDates, GetUserFlowQuotaDates} {
			assert.Equal(t, "The time range cannot exceed {{days}} days", callLogHandler(t, handler, 1, common.RoleCommonUser, tooLong)[0]["message_key"])
			assert.Equal(t, true, callLogHandler(t, handler, 1, common.RoleCommonUser, fortyDays)[0]["success"])
		}

		// Without a start, a user's search reaches back the whole range.
		listed := callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, "")[0]
		assert.Equal(t, true, listed["success"])
		assert.EqualValues(t, 1, listed["data"].(map[string]any)["total"])

		logSetting.MaxRangeDays = 400
		assert.Equal(t, true, callLogHandler(t, GetUserLogs, 1, common.RoleCommonUser, tooLong)[0]["success"])
		logSetting.MaxRangeDays = previousSetting.MaxRangeDays
	})

	t.Run("user export switch", func(t *testing.T) {
		logSetting.UserExportEnabled = false
		t.Cleanup(func() { logSetting.UserExportEnabled = previousSetting.UserExportEnabled })
		disabled := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, disabled, 1)
		assert.Equal(t, "Log export is disabled", disabled[0]["message_key"])
		assert.Equal(t, true, callLogHandler(t, ExportUserLogs, 3, common.RoleAdminUser, recent)[0]["success"], "administrators export their own logs even when users cannot")
	})

	t.Run("one export per user", func(t *testing.T) {
		release, ok, err := service.AcquireLogExportLock(1)
		require.NoError(t, err)
		require.True(t, ok)
		busy := callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent)
		require.Len(t, busy, 1)
		assert.Equal(t, "Another log export is running. Try again after it finishes.", busy[0]["message_key"])
		other := callLogHandler(t, ExportUserLogs, 2, common.RoleCommonUser, recent)
		assert.Equal(t, true, other[len(other)-1]["success"], "other users are not blocked")
		release()
		assert.Len(t, callLogHandler(t, ExportUserLogs, 1, common.RoleCommonUser, recent), 2)
	})
}

func TestAcquireLogExportLock(t *testing.T) {
	for _, useRedis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%v", useRedis), func(t *testing.T) {
			previousRedis, previousClient := common.RedisEnabled, common.RDB
			common.RedisEnabled = useRedis
			if useRedis {
				server := miniredis.RunT(t)
				common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
				require.NoError(t, common.RDB.Ping(context.Background()).Err())
			}
			t.Cleanup(func() { common.RedisEnabled, common.RDB = previousRedis, previousClient })

			release, ok, err := service.AcquireLogExportLock(1)
			require.NoError(t, err)
			require.True(t, ok)
			_, ok, err = service.AcquireLogExportLock(1)
			require.NoError(t, err)
			assert.False(t, ok, "a second export of the same user must wait")
			releaseOther, ok, err := service.AcquireLogExportLock(2)
			require.NoError(t, err)
			assert.True(t, ok)
			releaseOther()
			release()
			releaseAgain, ok, err := service.AcquireLogExportLock(1)
			require.NoError(t, err)
			assert.True(t, ok, "a finished export frees the user")
			releaseAgain()
		})
	}
}
