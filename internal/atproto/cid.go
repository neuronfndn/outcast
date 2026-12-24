package atproto

import (
	"cmp"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

var errCID = errors.New("not a record")

var base32Lower = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// CID is the fingerprint of a record: the SHA-256 of its one form in DAG-CBOR.
// The record has to be decoded with numbers as json.Number.
func CID(record any) (string, error) {
	b, err := cbor(nil, record, 0)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return "b" + base32Lower.EncodeToString(append([]byte{1, 0x71, 0x12, 32}, sum[:]...)), nil
}

func cborHead(out []byte, kind byte, n uint64) []byte {
	kind <<= 5
	switch {
	case n < 24:
		return append(out, kind|byte(n))
	case n < 1<<8:
		return append(out, kind|24, byte(n))
	case n < 1<<16:
		return binary.BigEndian.AppendUint16(append(out, kind|25), uint16(n))
	case n < 1<<32:
		return binary.BigEndian.AppendUint32(append(out, kind|26), uint32(n))
	}
	return binary.BigEndian.AppendUint64(append(out, kind|27), n)
}

func cbor(out []byte, v any, depth int) ([]byte, error) {
	if depth > 32 {
		return nil, errCID
	}
	var err error
	switch v := v.(type) {
	case nil:
		return append(out, 0xf6), nil
	case bool:
		if v {
			return append(out, 0xf5), nil
		}
		return append(out, 0xf4), nil
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return nil, errCID // records have no fractions
		}
		if n < 0 {
			return cborHead(out, 1, uint64(-(n + 1))), nil
		}
		return cborHead(out, 0, uint64(n)), nil
	case string:
		if !utf8.ValidString(v) {
			return nil, errCID
		}
		return append(cborHead(out, 3, uint64(len(v))), v...), nil
	case []any:
		out = cborHead(out, 4, uint64(len(v)))
		for _, x := range v {
			if out, err = cbor(out, x, depth+1); err != nil {
				return nil, err
			}
		}
		return out, nil
	case map[string]any:
		if link, ok := v["$link"].(string); ok && len(v) == 1 {
			raw, err := base32Lower.DecodeString(strings.TrimPrefix(link, "b"))
			if err != nil || !strings.HasPrefix(link, "b") {
				return nil, errCID
			}
			return append(append(cborHead(append(out, 0xd8, 42), 2, uint64(len(raw)+1)), 0), raw...), nil
		}
		if text, ok := v["$bytes"].(string); ok && len(v) == 1 {
			raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(text, "="))
			if err != nil {
				return nil, errCID
			}
			return append(cborHead(out, 2, uint64(len(raw))), raw...), nil
		}
		out = cborHead(out, 5, uint64(len(v)))
		for _, k := range slices.SortedFunc(maps.Keys(v), func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) }) {
			if out, err = cbor(out, k, depth+1); err != nil {
				return nil, err
			}
			if out, err = cbor(out, v[k], depth+1); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, errCID
}
