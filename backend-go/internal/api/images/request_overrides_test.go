package images

import (
	"bytes"
	"mime/multipart"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
)

func TestImageOverrides_MultipartKeepsFilesAndReplacesRepeatedFields(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range [][2]string{{"model", "alias"}, {"stream", "false"}, {"stream", "true"}, {"partial_images", "2"}, {"quality", "low"}, {"output_format", "jpeg"}} {
		require.NoError(t, writer.WriteField(field[0], field[1]))
	}
	file, err := writer.CreateFormFile("image", "sample.png")
	require.NoError(t, err)
	_, err = file.Write([]byte{0, 1, 2})
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	var channel config.UpstreamConfig
	channel.DefaultModel = "target"
	channel.ImagesOutputFormat = "png"
	channel.ImagesForceNonStream = true
	channel.ImagesExtraParams = map[string]string{"quality": "high", "output_format": "jpeg", "seed": "37"}
	mapped, contentType, err := applyImagesModelMapping(writer.FormDataContentType(), body.Bytes(), &channel)
	require.NoError(t, err)
	boundary, ok := codec.MultipartBoundary(contentType)
	require.True(t, ok)
	parts, err := codec.ParseMultipartParts(mapped, boundary)
	require.NoError(t, err)
	values := make(map[string][]string)
	for _, part := range parts {
		if part.FormName == "image" {
			require.Equal(t, "sample.png", part.FileName)
		}
		values[part.FormName] = append(values[part.FormName], string(part.Content))
	}
	require.Equal(t, map[string][]string{"image": {"\x00\x01\x02"}, "model": {"target"}, "quality": {"high"}, "output_format": {"png"}, "seed": {"37"}, "stream": {"false", "false"}}, values)
}

func TestImageOverrides_OutputFormatWinsWithoutChangingChannel(t *testing.T) {
	up := &config.UpstreamConfig{
		UpstreamIdentity: config.UpstreamIdentity{ServiceType: "openai"},
		UpstreamImages: config.UpstreamImages{
			ImagesOutputFormat: "png",
			ImagesExtraParams:  map[string]string{"output_format": "jpeg", "quality": "high", "frame_count": "3"},
		},
	}
	request := []byte(`{"model":"image","prompt":"sample","quality":"low","stream":true}`)
	body, _, err := applyImagesModelMapping("application/json", request, up)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"image","prompt":"sample","quality":"high","stream":true,"output_format":"png"}`, string(body))
	require.Equal(t, "jpeg", up.ImagesExtraParams["output_format"])
	up.ImagesExtraParams = nil
	up.ImagesForceNonStream = true
	body, _, err = applyImagesModelMapping("application/json", request, up)
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"image","prompt":"sample","quality":"low","stream":false,"output_format":"png"}`, string(body))
}
