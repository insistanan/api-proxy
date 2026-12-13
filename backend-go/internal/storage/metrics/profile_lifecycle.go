package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
)

const maxProfiles = 4096
const profileIdleTTL = 24 * time.Hour

// ProfileIdentity 的数组下标仅供展示，身份由协议和稳定渠道 ID 决定。
type ProfileIdentity struct {
	Kind  string
	ID    string
	Index int
}

func isSimpleJSONString(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b >= 0x7f || b == '"' || b == '\\' || b == '<' || b == '>' || b == '&' {
			return false
		}
	}
	return true
}

func appendSimpleJSONStringArray(dst []byte, items []string) ([]byte, bool) {
	dst = append(dst, '[')
	for i, item := range items {
		if !isSimpleJSONString(item) {
			return nil, false
		}
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, '"')
		dst = append(dst, item...)
		dst = append(dst, '"')
	}
	dst = append(dst, ']')
	return dst, true
}

func ProfileCredentials(keys []string) string {
	var encoded []byte
	var stack [256]byte
	switch len(keys) {
	case 0:
		if keys == nil {
			encoded = []byte("null")
		} else {
			encoded = []byte("[]")
		}
	case 1:
		if buf, ok := appendSimpleJSONStringArray(stack[:0], keys); ok {
			encoded = buf
		} else {
			encoded = codec.MustMarshal(keys)
		}
	default:
		ordered := keys
		if !slices.IsSorted(keys) {
			ordered = slices.Clone(keys)
			slices.Sort(ordered)
		}
		if buf, ok := appendSimpleJSONStringArray(stack[:0], ordered); ok {
			encoded = buf
		} else {
			encoded = codec.MustMarshal(ordered)
		}
	}
	digest := sha256.Sum256(encoded)
	var hexBuf [64]byte
	hex.Encode(hexBuf[:], digest[:])
	return string(hexBuf[:])
}

func (pm *ProfileManager) SetIdentityValidator(valid func(ProfileIdentity, string, string) bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.validIdentity = valid
}

// 在途请求持有画像租约；只回收已空闲的画像，旧凭据仅保留摘要。
func (pm *ProfileManager) pruneLocked(now time.Time, makeRoom bool) {
	var oldestKey string
	var oldest time.Time
	for key, profile := range pm.profiles {
		profile.mu.RLock()
		active, last := profile.ActiveRequests, profile.lastUsed
		identity, baseURL, credentials := profile.Identity, profile.BaseURL, profile.credentialDigest
		profile.mu.RUnlock()
		if active != 0 {
			continue
		}
		if now.Sub(last) >= profileIdleTTL || pm.validIdentity != nil && !pm.validIdentity(identity, baseURL, credentials) {
			delete(pm.profiles, key)
			continue
		}
		if oldest.IsZero() || last.Before(oldest) {
			oldestKey, oldest = key, last
		}
	}
	if makeRoom && len(pm.profiles) >= maxProfiles && oldestKey != "" {
		delete(pm.profiles, oldestKey)
	}
}
