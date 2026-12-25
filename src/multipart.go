package main

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
)

func isModelPart(part *multipart.Part) bool {
	return part.FormName() == "model" && part.FileName() == ""
}

func extractMultipartModel(body []byte, boundary string) (string, error) {
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	var model string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("invalid multipart body: %w", err)
		}
		if !isModelPart(part) {
			continue
		}
		if model != "" {
			return "", fmt.Errorf("multiple 'model' fields in multipart body")
		}
		value, err := io.ReadAll(part)
		if err != nil {
			return "", fmt.Errorf("could not read multipart model: %w", err)
		}
		if len(value) == 0 {
			return "", fmt.Errorf("empty 'model' field in multipart body")
		}
		model = string(value)
	}
	if model == "" {
		return "", fmt.Errorf("missing 'model' field in multipart body")
	}
	return model, nil
}

// rewriteMultipartModel changes only the model field. Copy the other parts
// raw to preserve file contents and any transfer encodings.
func rewriteMultipartModel(body []byte, boundary, model string) ([]byte, string, error) {
	var out bytes.Buffer
	writer := multipart.NewWriter(&out)
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		var content io.Reader = part
		if isModelPart(part) {
			part.Header.Del("Content-Transfer-Encoding")
			part.Header.Del("Content-Length")
			content = bytes.NewBufferString(model)
		}
		dst, err := writer.CreatePart(part.Header)
		if err != nil {
			return nil, "", err
		}
		if _, err := io.Copy(dst, content); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return out.Bytes(), writer.FormDataContentType(), nil
}
