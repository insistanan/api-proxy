package availability

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
)

// BuildRows 过滤已移除的凭据并合并当前渠道的配置模型与历史观测。
func BuildRows(upstreams []config.UpstreamConfig, aggregates []Aggregate, cooldowns map[string]int64, now time.Time) []Row {
	modelsByChannel := make(map[string]map[string][]Aggregate)
	addModel := func(channelID, model string, samples ...Aggregate) {
		model = strings.TrimSpace(model)
		if channelID == "" || model == "" {
			return
		}
		if modelsByChannel[channelID] == nil {
			modelsByChannel[channelID] = make(map[string][]Aggregate)
		}
		modelsByChannel[channelID][model] = append(modelsByChannel[channelID][model], samples...)
	}
	for _, upstream := range upstreams {
		addModel(upstream.ID, upstream.DefaultModel)
		if upstream.ServiceType == "responses" {
			addModel(upstream.ID, upstream.ResponsesModel)
		}
		for source, targets := range upstream.ModelMapping {
			for _, target := range targets {
				channelID := upstream.ID
				if override := upstream.ModelMappingChannels[source][target]; override != "" {
					channelID = override
				}
				addModel(channelID, target)
			}
		}
	}
	for _, sample := range aggregates {
		addModel(sample.ChannelID, sample.Model, sample)
	}
	rows := []Row{}
	for _, upstream := range upstreams {
		if upstream.Status == config.ChannelStatusDeleted {
			continue
		}
		candidates := Candidates(upstream, cooldowns)
		for model, samples := range modelsByChannel[upstream.ID] {
			rows = append(rows, Summarize(upstream.ID, upstream.Name, model, candidates, samples, now))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ChannelID == rows[j].ChannelID {
			return rows[i].Model < rows[j].Model
		}
		if rows[i].ChannelName != rows[j].ChannelName {
			return rows[i].ChannelName < rows[j].ChannelName
		}
		return rows[i].ChannelID < rows[j].ChannelID
	})
	return rows
}

func Candidates(upstream config.UpstreamConfig, cooldowns map[string]int64) []Candidate {
	if upstream.Ignore429 {
		// 共享准入冷却可能来自其他渠道，不代表本渠道正在等待。
		cooldowns = nil
	}
	result := []Candidate{}
	seen := make(map[string]bool)
	for _, baseURL := range upstream.GetAllBaseURLs() {
		upstream.BaseURL = baseURL
		endpoint := "地址格式异常"
		if parsed, err := url.Parse(baseURL); err == nil {
			endpoint = parsed.Scheme + "://" + parsed.Host
		}
		for keyIndex, key := range upstream.APIKeys {
			if slices.Contains(upstream.DisabledAPIKeys, key) {
				continue
			}
			identity := upstream.RequestIdentity(key)
			id := identity.Fingerprint()
			if seen[id] {
				continue
			}
			seen[id] = true
			label := fmt.Sprintf("Key %d · %s", keyIndex+1, id[:8])
			if upstream.BuiltinProvider != "" {
				label = "免 Key · " + id[:8]
			}
			result = append(result, Candidate{ID: id, Label: label, Endpoint: endpoint, Protocol: identity.Protocol, CooldownUntil: cooldowns[id]})
		}
	}
	return result
}

// RankRows 与翻译目录采用相同的样本时段、成功率、样本量和最近出现时间顺序。
func RankRows(upstreams []config.UpstreamConfig, rows []Row) []Row {
	allowed := make(map[string]bool)
	for _, upstream := range upstreams {
		allowed[upstream.ID] = upstream.Status == config.ChannelStatusActive && !upstream.ExcludeFromConversation
	}
	ranked := []Row{}
	for _, row := range rows {
		if allowed[row.ChannelID] && row.Eligible() > 0 {
			ranked = append(ranked, row)
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return Better(ranked[i], ranked[j]) })
	return ranked
}

// Better 可用于合并不同入口的排名，不丢失渠道所属协议。
func Better(left, right Row) bool {
	lc, rc := left.Counts, right.Counts
	lr, rr := left.Recent.Eligible() > 0, right.Recent.Eligible() > 0
	if lr != rr {
		return lr
	}
	if lr {
		lc = left.Recent
	}
	if rr {
		rc = right.Recent
	}
	lt, rt := lc.Eligible(), rc.Eligible()
	if lt == 0 || rt == 0 {
		return lt > rt
	}
	lrate, rrate := float64(lc.Success)/float64(lt), float64(rc.Success)/float64(rt)
	if lrate != rrate {
		return lrate > rrate
	}
	if lt != rt {
		return lt > rt
	}
	return left.LastSeen > right.LastSeen
}
