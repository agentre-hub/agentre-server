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

// OpenPayload 解开载荷里每一把非空 key。有一把打不开——包括存着的不是密文——整份就报错，
// 绝不把存着的值当 key 交出去。
func OpenPayload(c *Cipher, ref Ref, payload string) (string, error) {
	out, _, err := rewriteAPIKeys(payload, func(v string) (string, bool, error) {
		opened, err := c.Open(ref, v)
		return opened, true, err
	})
	return out, err
}

// Inspection 是 InspectPayload 对一份载荷的判定，各项针对载荷里任意一把 key。
type Inspection struct {
	// MissingKeyID 是某段密文要用、而没有配置的密钥编号；空串 = 没有这样的密文。
	// 没配密钥时，任何一段带编号的密文都算。
	MissingKeyID string
	// UsesOldKey：还有密文的编号是旧密钥的，打不开的也算——移除旧密钥之后它就成了
	// 「密钥没有配置」。
	UsesOldKey bool
	// Damaged：有值不是密文、信封残缺，或编号认得却打不开；载荷本身解不开也算。
	Damaged bool
}

// InspectValue 判定单条密文能不能由 c 打开、用的是哪把密钥。空串无异常。
func InspectValue(c *Cipher, ref Ref, stored string) Inspection {
	if stored == "" {
		return Inspection{}
	}
	var out Inspection
	keyID, _, ok := splitEnvelope(stored)
	if !ok {
		out.Damaged = true
		return out
	}
	if !c.hasKey(keyID) {
		out.MissingKeyID = keyID
		return out
	}
	if keyID != c.currentID {
		out.UsesOldKey = true
	}
	if _, err := c.Open(ref, stored); err != nil {
		out.Damaged = true
	}
	return out
}

// ResealValue 把用旧密钥加密的单条密文换成用当前密钥加密，交回有没有换过。
// 空串、已是当前密钥、非密文或打不开的密文均原样交回。
func ResealValue(c *Cipher, ref Ref, stored string) (string, bool, error) {
	if stored == "" {
		return stored, false, nil
	}
	keyID, _, ok := splitEnvelope(stored)
	if !ok || !c.hasKey(keyID) || keyID == c.currentID {
		return stored, false, nil
	}
	plain, err := c.Open(ref, stored)
	if err != nil {
		return stored, false, nil
	}
	sealed, err := c.Seal(ref, plain)
	if err != nil {
		return "", false, err
	}
	return sealed, true, nil
}

// InspectPayload 判定一份载荷里的 key 能不能由 c 打开、用的是哪把密钥。不改任何东西。
func InspectPayload(c *Cipher, ref Ref, payload string) Inspection {
	var out Inspection
	_, _, err := rewriteAPIKeys(payload, func(v string) (string, bool, error) {
		keyID, _, ok := splitEnvelope(v)
		if !ok {
			out.Damaged = true
			return v, false, nil
		}
		if !c.hasKey(keyID) {
			out.MissingKeyID = keyID
			return v, false, nil
		}
		if keyID != c.currentID {
			out.UsesOldKey = true
		}
		if _, err := c.Open(ref, v); err != nil {
			out.Damaged = true
		}
		return v, false, nil
	})
	if err != nil {
		out.Damaged = true
	}
	return out
}

// ResealPayload 把载荷里用旧密钥加密的 key 换成用当前密钥加密，交回有没有换过。别的值一律
// 原样：当前密钥的、打不开的、不是密文的。没有可换的时载荷逐字节原样交回。
func ResealPayload(c *Cipher, ref Ref, payload string) (string, bool, error) {
	return rewriteAPIKeys(payload, func(v string) (string, bool, error) {
		keyID, _, ok := splitEnvelope(v)
		if !ok || !c.hasKey(keyID) || keyID == c.currentID {
			return v, false, nil
		}
		plain, err := c.Open(ref, v)
		if err != nil {
			// 打不开的密文按数据损坏处理：原样保留，不挡住同一份载荷里其它的 key。
			return v, false, nil
		}
		sealed, err := c.Seal(ref, plain)
		return sealed, true, err
	})
}

// StripPayload 删掉载荷里每一层键名是 api_key 的键（不论值是什么），其余键原样：给不该拿到
// key 的设备下发 llm_provider 时用。没有可删的键时载荷逐字节原样交回。解不开的载荷报错，
// 错误里不带载荷内容。
func StripPayload(payload string) (string, error) {
	return editPayload(payload, func(root any) (bool, error) { return stripAPIKeys(root), nil })
}

// rewriteAPIKeys 对每一个非空的 key 字符串调 fn；fn 交回的 changed 全为假时载荷原样
// 交回。解不开的载荷报错，错误里不带载荷内容。
func rewriteAPIKeys(payload string, fn func(string) (string, bool, error)) (string, bool, error) {
	changed := false
	out, err := editPayload(payload, func(root any) (bool, error) {
		var err error
		changed, err = walkAPIKeys(root, fn)
		return changed, err
	})
	return out, changed, err
}

// editPayload 解开载荷、交给 edit 就地改；edit 报告没改时载荷原样交回，不重编码。
func editPayload(payload string, edit func(root any) (bool, error)) (string, error) {
	if len(bytes.TrimSpace([]byte(payload))) == 0 {
		return payload, nil
	}
	dec := json.NewDecoder(strings.NewReader(payload))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return "", errDecodePayload
	}
	changed, err := edit(root)
	if err != nil {
		return "", err
	}
	if !changed {
		return payload, nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// 不转义 < > &：载荷里的 URL 与名称按原样存，与桌面端写下的字节一致。
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		return "", fmt.Errorf("providerkey: encode payload: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// stripAPIKeys 就地删掉 node 里每一层的 api_key，报告删没删过。
func stripAPIKeys(node any) bool {
	stripped := false
	switch t := node.(type) {
	case map[string]any:
		for key, value := range t {
			if isAPIKeyName(key) {
				delete(t, key)
				stripped = true
				continue
			}
			if stripAPIKeys(value) {
				stripped = true
			}
		}
	case []any:
		for _, value := range t {
			if stripAPIKeys(value) {
				stripped = true
			}
		}
	}
	return stripped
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
