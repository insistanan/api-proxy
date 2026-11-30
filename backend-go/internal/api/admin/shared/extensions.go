package shared

import "insistanan/api-proxy/internal/clients"

// WithSkillsLock 串行化 Git、目录迁移与 Skills 管理操作。
func WithSkillsLock(skillsAPI *clients.SkillsAPI, fn func() error) error {
	if skillsAPI != nil {
		return skillsAPI.WithLock(fn)
	}
	return fn()
}
