package metrics

// SyncToProfile 将现有指标同步到性能画像（用于初始化）
func (m *MetricsManager) SyncToProfile(pm *ProfileManager, baseURL string, apiKeys []string, model string, identity ProfileIdentity) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	profile := pm.GetOrCreateProfile(baseURL, apiKeys, model, identity)
	if profile == nil {
		return
	}

	var totalReq, totalSuccess int64
	var recentSuccessCount, totalRecent int
	for _, km := range m.existingKeyMetrics([]string{baseURL}, apiKeys, identity.Index) {
		totalReq += km.RequestCount
		totalSuccess += km.SuccessCount
		totalRecent += len(km.recentResults)
		for _, success := range km.recentResults {
			if success {
				recentSuccessCount++
			}
		}
	}

	profile.mu.Lock()
	defer profile.mu.Unlock()

	if totalReq > 0 {
		profile.SuccessRate = float64(totalSuccess) / float64(totalReq) * 100
	} else {
		profile.SuccessRate = 100.0
	}

	if totalRecent > 0 {
		profile.RecentSuccessRate = float64(recentSuccessCount) / float64(totalRecent) * 100
	} else {
		profile.RecentSuccessRate = profile.SuccessRate
	}
}
