package pki

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/tjfoc/gmsm/sm4"
)

// 密文格式版本：1 = AES-256-GCM，2 = SM4-GCM。
// 版本号写在密文首字节，Open 按版本选择算法，因此切换算法后旧密文仍可解密。
const (
	keyringVersionAES byte = 1
	keyringVersionSM4 byte = 2
)

// Keyring 加密落库的 CA/节点私钥。
//
// 密钥由配置中的 pki_secret 经 HKDF-SHA256 派生；默认 AES-256-GCM，
// 配置 crypto_algorithm=sm4 时新写入使用 SM4-GCM（国密合规场景）。
type Keyring struct {
	aesAEAD cipher.AEAD
	sm4AEAD cipher.AEAD
	seal    byte // 写入时使用的算法版本
}

// NewKeyring 使用默认算法（AES-256-GCM）构造 Keyring。
func NewKeyring(secret string) (*Keyring, error) {
	return NewKeyringWithAlgorithm(secret, "aes")
}

// NewKeyringWithAlgorithm 按算法构造 Keyring；algorithm 支持 aes / sm4。
//
// 无论选择哪种算法，Keyring 同时持有两套 AEAD 用于解密历史密文，
// 保证切换算法（含回滚）时既有数据仍可读取。
func NewKeyringWithAlgorithm(secret, algorithm string) (*Keyring, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, errors.New("pki: 加密密钥（pki_secret）不能为空")
	}
	aesKey := hkdfSHA256([]byte(secret), []byte("sdwan-pki-salt-v1"), "github.com/cctomato03/sdwan-controller/pki/storage-key/v1", 32)
	// SM4 分组密钥固定 16 字节，使用独立 info 派生，避免与 AES 密钥复用。
	sm4Key := hkdfSHA256([]byte(secret), []byte("sdwan-pki-salt-v1"), "github.com/cctomato03/sdwan-controller/pki/storage-key/sm4/v1", 16)

	aesBlock, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, fmt.Errorf("pki: 初始化 AES 失败: %w", err)
	}
	aesAEAD, err := cipher.NewGCM(aesBlock)
	if err != nil {
		return nil, fmt.Errorf("pki: 初始化 AES-GCM 失败: %w", err)
	}
	sm4Block, err := sm4.NewCipher(sm4Key)
	if err != nil {
		return nil, fmt.Errorf("pki: 初始化 SM4 失败: %w", err)
	}
	sm4AEAD, err := cipher.NewGCM(sm4Block)
	if err != nil {
		return nil, fmt.Errorf("pki: 初始化 SM4-GCM 失败: %w", err)
	}

	version := keyringVersionAES
	switch strings.ToLower(strings.TrimSpace(algorithm)) {
	case "", "aes", "aes-256-gcm":
		version = keyringVersionAES
	case "sm4", "sm4-gcm":
		version = keyringVersionSM4
	default:
		return nil, fmt.Errorf("pki: 不支持的加密算法 %q（仅支持 aes / sm4）", algorithm)
	}
	return &Keyring{aesAEAD: aesAEAD, sm4AEAD: sm4AEAD, seal: version}, nil
}

// Algorithm 返回新写入使用的算法名。
func (k *Keyring) Algorithm() string {
	if k == nil {
		return ""
	}
	if k.seal == keyringVersionSM4 {
		return "sm4"
	}
	return "aes"
}

// Seal 加密明文，返回 base64(RawStd) 编码的密文。
func (k *Keyring) Seal(plain []byte) (string, error) {
	if k == nil || k.aesAEAD == nil || k.sm4AEAD == nil {
		return "", errors.New("pki: keyring 未初始化")
	}
	aead := k.aesAEAD
	if k.seal == keyringVersionSM4 {
		aead = k.sm4AEAD
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("pki: 生成随机数失败: %w", err)
	}
	out := make([]byte, 0, 1+len(nonce)+len(plain)+aead.Overhead())
	out = append(out, k.seal)
	out = append(out, nonce...)
	out = aead.Seal(out, nonce, plain, []byte("sdwan-pki"))
	return base64.RawStdEncoding.EncodeToString(out), nil
}

// Open 解密 Seal 生成的密文（兼容 AES/SM4 两种历史版本）。
func (k *Keyring) Open(enc string) ([]byte, error) {
	if k == nil || k.aesAEAD == nil || k.sm4AEAD == nil {
		return nil, errors.New("pki: keyring 未初始化")
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return nil, fmt.Errorf("pki: 密文编码非法: %w", err)
	}
	if len(raw) < 2 {
		return nil, errors.New("pki: 密文长度非法")
	}
	var aead cipher.AEAD
	switch raw[0] {
	case keyringVersionAES:
		aead = k.aesAEAD
	case keyringVersionSM4:
		aead = k.sm4AEAD
	default:
		return nil, fmt.Errorf("pki: 不支持的密文版本 %d", raw[0])
	}
	if len(raw) < 1+aead.NonceSize() {
		return nil, errors.New("pki: 密文长度非法")
	}
	nonce := raw[1 : 1+aead.NonceSize()]
	plain, err := aead.Open(nil, nonce, raw[1+aead.NonceSize():], []byte("sdwan-pki"))
	if err != nil {
		return nil, fmt.Errorf("pki: 解密失败（pki_secret 是否变更？）: %w", err)
	}
	return plain, nil
}

// hkdfSHA256 单块 HKDF（RFC 5869）实现，输出 keyLen 字节。
func hkdfSHA256(secret, salt []byte, info string, keyLen int) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write(secret)
	prk := mac.Sum(nil)

	var out, block []byte
	for i := byte(1); len(out) < keyLen; i++ {
		h := hmac.New(sha256.New, prk)
		h.Write(block)
		h.Write([]byte(info))
		h.Write([]byte{i})
		block = h.Sum(nil)
		out = append(out, block...)
	}
	return out[:keyLen]
}
