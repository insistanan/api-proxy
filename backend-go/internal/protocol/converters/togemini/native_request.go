package togemini

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/protocol/types"
)

var (
	thoughtSigNeedle      = []byte("thoughtSignature")
	thoughtSigSnakeNeedle = []byte("thought_signature")
	functionCallNeedle    = []byte("functionCall")
	unicodeEscapeNeedle   = []byte(`\u`)
	signatureDeleteFields = [...]string{"thoughtSignature", "thought_signature", "functionCall.thoughtSignature", "functionCall.thought_signature"}
)

// NativeRequest 只修改明确配置的签名字段，其他原生字段完整保留。
func NativeRequest(req *types.GeminiRequest, stripSignature, injectSignature bool) ([]byte, error) {
	body := req.RawJSON
	if len(body) == 0 {
		var err error
		body, err = json.Marshal(req)
		if err != nil {
			return nil, err
		}
	}
	if !stripSignature && !injectSignature {
		return body, nil
	}
	if stripSignature {
		if !bytes.Contains(body, thoughtSigNeedle) && !bytes.Contains(body, thoughtSigSnakeNeedle) && !bytes.Contains(body, unicodeEscapeNeedle) {
			return body, nil
		}
	} else {
		if !bytes.Contains(body, functionCallNeedle) && !bytes.Contains(body, unicodeEscapeNeedle) {
			return body, nil
		}
	}
	orig := body
	contents := gjson.GetBytes(orig, "contents")
	if !contents.IsArray() {
		return body, nil
	}
	cloned := false
	ensureMutable := func() {
		if !cloned {
			body = append([]byte(nil), orig...)
			cloned = true
		}
	}
	var editErr error
	i := 0
	contents.ForEach(func(_, content gjson.Result) bool {
		j := 0
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			if stripSignature {
				var basePath string
				for _, field := range signatureDeleteFields {
					if !part.Get(field).Exists() {
						continue
					}
					if basePath == "" {
						basePath = "contents." + strconv.Itoa(i) + ".parts." + strconv.Itoa(j) + "."
					}
					ensureMutable()
					var err error
					body, err = sjson.DeleteBytes(body, basePath+field)
					if err != nil {
						editErr = err
						return false
					}
				}
			} else if part.Get("functionCall").Exists() &&
				!part.Get("thoughtSignature").Exists() &&
				!part.Get("thought_signature").Exists() &&
				!part.Get("functionCall.thoughtSignature").Exists() &&
				!part.Get("functionCall.thought_signature").Exists() {
				ensureMutable()
				path := "contents." + strconv.Itoa(i) + ".parts." + strconv.Itoa(j) + ".thoughtSignature"
				var err error
				body, err = sjson.SetBytes(body, path, types.DummyThoughtSignature)
				if err != nil {
					editErr = err
					return false
				}
			}
			j++
			return true
		})
		if editErr != nil {
			return false
		}
		i++
		return true
	})
	if editErr != nil {
		return nil, editErr
	}
	return body, nil
}
