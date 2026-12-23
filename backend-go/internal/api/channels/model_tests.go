package channels

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

func SaveModelTest(store *modelcatalog.TestStore, cfg *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil || cfg == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "快捷测试存储未初始化"})
			return
		}
		var record modelcatalog.TestRecord
		if !common.BindJSONOrError(c, &record, "快捷测试记录格式无效") {
			return
		}
		upstreams, _, err := cfg.GetChannelConfig(record.Protocol)
		if err != nil || !slices.ContainsFunc(upstreams, func(u config.UpstreamConfig) bool {
			return u.ID == record.ChannelID && u.Status != config.ChannelStatusDeleted
		}) {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "测试对应的协议或渠道已不存在"})
			return
		}
		saved, err := store.Save(c.Request.Context(), record)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, modelcatalog.ErrInvalidTestRecord) {
				status = http.StatusBadRequest
			}
			c.JSON(status, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, saved)
	})
}

type testedModelRow struct {
	availability.Row
	Tests []modelcatalog.TestRecord `json:"tests"`
}

// 测试过但尚无请求统计的模型也进入列表，不把测试结论伪造为可用性样本。
func modelRowsWithTests(upstreams []config.UpstreamConfig, aggregates []availability.Aggregate, cooldowns map[string]int64, records []modelcatalog.TestRecord, now time.Time) []testedModelRow {
	byModel := make(map[[2]string][]modelcatalog.TestRecord)
	for _, record := range records {
		key := [2]string{record.ChannelID, record.Model}
		byModel[key] = append(byModel[key], record)
		aggregates = append(aggregates, availability.Aggregate{ChannelID: record.ChannelID, Model: record.Model})
	}
	rows := availability.BuildRows(upstreams, aggregates, cooldowns, now)
	result := make([]testedModelRow, 0, len(rows))
	for _, row := range rows {
		tests := byModel[[2]string{row.ChannelID, row.Model}]
		if tests == nil {
			tests = []modelcatalog.TestRecord{}
		}
		result = append(result, testedModelRow{Row: row, Tests: tests})
	}
	return result
}
