package util

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

var versionedBaseURL = regexp.MustCompile(`/v\d+$`)

// ProtocolAnthropicMessages 表示上游厂商本身接受 Anthropic Messages 协议
// （如火山方舟 Agent Plan 的 /api/plan）。此时网关只做透传，不做协议转换。
const ProtocolAnthropicMessages = "anthropic_messages"

func IsAnthropicProtocol(protocol string) bool {
	return protocol == ProtocolAnthropicMessages
}

// NewID 生成一个 UUID v4 形状的字符串，用作 request_id 及各实体 id。
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// HasVersionedBaseURL 判断厂商 Base URL 是否已自带版本号（/v1、/v3、/v4 等）。
// 火山方舟 /api/v3、Agent Plan /api/plan/v3、智谱 /api/paas/v4 都属于这一类。
// /v1beta 之类的非纯数字版本段不匹配，避免误判。
func HasVersionedBaseURL(baseURL string) bool {
	return versionedBaseURL.MatchString(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
}

// UpstreamPath 把网关对外的 /v1/... 映射到厂商实际路径。
// 规则：显式 openai_compatible_no_v1 去掉 /v1；Base URL 已带 /v1 /v3 /v4 等版本号时也去掉
// /v1（因为客户端约定是把 /chat/completions 直接拼在版本化 Base URL 后面）；其余保持原样。
func UpstreamPath(protocol, baseURL, incoming string) string {
	if protocol == "openai_compatible_no_v1" || HasVersionedBaseURL(baseURL) {
		return strings.TrimPrefix(incoming, "/v1")
	}
	return incoming
}

// HashKey 用服务端 pepper 计算客户 key 的 HMAC-SHA256 十六进制摘要。
func HashKey(pepper []byte, token string) string {
	m := hmac.New(sha256.New, pepper)
	_, _ = m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

// EncryptKey 使用 AES-256-GCM 加密上游 key，布局为 nonce(12) || ciphertext || tag。
func EncryptKey(masterKey, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// DecryptKey 是 EncryptKey 的逆操作。
func DecryptKey(masterKey, blob []byte) ([]byte, error) {
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(blob) < gcm.NonceSize()+gcm.Overhead() {
		return nil, fmt.Errorf("ciphertext too short")
	}
	nonce, ct := blob[:gcm.NonceSize()], blob[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, nil)
}

// EstimateTokens 是保守的本地 token 估算：按字符数/2 计，对中文偏保守、对英文偏高。
// 只用于预扣上限和上游未返回 usage 时的兜底，真实计费应以服务端 tokenizer 为准。
func EstimateTokens(s string) int {
	if s == "" {
		return 0
	}
	return utf8.RuneCountInString(s)/2 + 1
}

// KeyHint 生成可安全展示的掩码，例如 sk-wb-1a2b…9f8e。
func KeyHint(token string) string {
	if len(token) <= 12 {
		return "***"
	}
	return token[:8] + "…" + token[len(token)-4:]
}
