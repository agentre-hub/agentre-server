package providerkey

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// errDecodePayload 不包 json 的原始错误：那条消息会引用出错位置附近的载荷字节。
var errDecodePayload = errors.New("providerkey: decode payload: invalid json")

// 载荷级的加解密：llm_provider 载荷里每一个键名是 api_key 的字符串值（键名按
// syncwire.GuardPayload 同一套归一化比较，apiKey / api-key 一并算，任意层级——守卫在
// llm_provider 里放行的正是这些），其余键原样。没有要改的值时载荷逐字节原样交回，
// 不重编码。

// SealPayload 加密载荷里每一把非空 key。用于上行与控制台写入：进来的值一律当明文。
func SealPayload(c *Cipher, ref Ref, payload string) (string, error) {
	out, _, err := rewriteAPIKeys(payload, func(v string) (string, bool, error) {
		sealed, err := c.Seal(ref, v)
		return sealed, true, err
	})
	return out, err
}

// SealPlaintextPayload 只加密还是明文的 key，已是密文的原样保留；changed 报告有没有
// 改写。用于升级迁移：跑两遍与跑一遍结果相同。
func SealPlaintextPayload(c *Cipher, ref Ref, payload string) (out string, changed bool, err error) {
	return rewriteAPIKeys(payload, func(v string) (string, bool, error) {
		if IsSealed(v) {
			return v, false, nil
		}
		sealed, err := c.Seal(ref, v)
		return sealed, true, err
	})
}

// OpenPayload 解开载荷里每一段密文；迁移之前的明文原样保留。
func OpenPayload(c *Cipher, ref Ref, payload string) (string, error) {
	out, _, err := rewriteAPIKeys(payload, func(v string) (string, bool, error) {
		if !IsSealed(v) {
			return v, false, nil
		}
		opened, err := c.Open(ref, v)
		return opened, true, err
	})
	return out, err
}

// rewriteAPIKeys 对每一个非空的 key 字符串调 fn；fn 交回的 changed 全为假时载荷原样
// 交回。解不开的载荷报错，错误里不带载荷内容。
func rewriteAPIKeys(payload string, fn func(string) (string, bool, error)) (string, bool, error) {
	if len(bytes.TrimSpace([]byte(payload))) == 0 {
		return payload, false, nil
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return "", false, errDecodePayload
	}
	changed, err := walkAPIKeys(root, fn)
	if err != nil {
		return "", false, err
	}
	if !changed {
		return payload, false, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// 不转义 < > &：载荷里的 URL 与名称按原样存，与桌面端写下的字节一致。
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return "", false, fmt.Errorf("providerkey: encode payload: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), true, nil
}

func walkAPIKeys(node any, fn func(string) (string, bool, error)) (bool, error) {
	changed := false
	switch t := node.(type) {
	case map[string]any:
		for key, value := range t {
			if s, ok := value.(string); ok && s != "" && isAPIKeyName(key) {
				next, did, err := fn(s)
				if err != nil {
					return false, err
				}
				if did {
					t[key] = next
					changed = true
				}
				continue
			}
			did, err := walkAPIKeys(value, fn)
			if err != nil {
				return false, err
			}
			changed = changed || did
		}
	case []any:
		for _, value := range t {
			did, err := walkAPIKeys(value, fn)
			if err != nil {
				return false, err
			}
			changed = changed || did
		}
	}
	return changed, nil
}

// isAPIKeyName 与 syncwire.GuardPayload 的键名归一化同一口径：忽略大小写与 _ - 空格。
func isAPIKeyName(key string) bool {
	norm := strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(key))
	return norm == "apikey"
}
