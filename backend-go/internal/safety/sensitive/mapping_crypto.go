package sensitive

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"fmt"
)

// deriveMappingKey 用标准库 HKDF-SHA256 从主密钥按用途派生 32 字节子钥，
// 保持与历史实现一致的 salt、info 和哈希算法。
func deriveMappingKey(masterKey []byte, info string) ([32]byte, error) {
	derived, err := hkdf.Key(sha256.New, masterKey, []byte(hkdfSaltMappingStore), info, 32)
	if err != nil {
		return [32]byte{}, fmt.Errorf("派生映射密钥(%s)失败: %w", info, err)
	}
	var out [32]byte
	copy(out[:], derived)
	return out, nil
}

// deriveMappingKeys 从主密钥派生加密与索引两把独立子钥。
func deriveMappingKeys(masterKey []byte) (encKey, macKey [32]byte, err error) {
	encKey, err = deriveMappingKey(masterKey, "enc")
	if err != nil {
		return [32]byte{}, [32]byte{}, err
	}
	macKey, err = deriveMappingKey(masterKey, "mac")
	if err != nil {
		return [32]byte{}, [32]byte{}, err
	}
	return encKey, macKey, nil
}

// newMappingAEAD 构造带 96 位随机 nonce 的 AES-256-GCM AEAD，输出格式为 nonce || ciphertext || tag，
// 与历史手工拼接格式逐字节兼容。标准库要求同一密钥随机 nonce 累计加密不超过 2^32 次；
// 当前映射库单表上限 mappingMaxRows=100_000 远低于该界，长期累计计数由后续密钥版本化承接。
func newMappingAEAD(encKey [32]byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(encKey[:])
	if err != nil {
		return nil, fmt.Errorf("初始化映射加密器失败: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("初始化映射 GCM 失败: %w", err)
	}
	return aead, nil
}
