package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net/textproto"
	"os"
	"strings"
)

type multipartBody struct {
	file        *os.File
	size        int64
	fileSize    int64
	sha256      string
	fileSHA256  string
	contentType string
}

func (b *multipartBody) Close() error {
	if b == nil || b.file == nil {
		return nil
	}
	name := b.file.Name()
	closeErr := b.file.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		return closeErr
	}
	return removeErr
}

var quoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, `\"`, "\r", "", "\n", "")

// buildMultipart spools a multipart/form-data body with a single "file" part
// into a temp file, returning its size, SHA-256, and content type. The temp
// file can be read concurrently through SectionReaders.
func buildMultipart(tempDir, name, contentType string, src io.Reader) (*multipartBody, error) {
	tmp, err := os.CreateTemp(tempDir, "ark-master-upload-*")
	if err != nil {
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}

	hash := sha256.New()
	rawHash := sha256.New()
	mw := multipart.NewWriter(io.MultiWriter(tmp, hash))

	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name="file"; filename="%s"`, quoteEscaper.Replace(name)))
	if contentType != "" {
		header.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(header)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("create multipart part: %w", err)
	}
	fileSize, err := io.Copy(part, io.TeeReader(src, rawHash))
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("copy upload stream: %w", err)
	}
	if err := mw.Close(); err != nil {
		cleanup()
		return nil, fmt.Errorf("close multipart writer: %w", err)
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err != nil {
		cleanup()
		return nil, fmt.Errorf("measure multipart body: %w", err)
	}
	return &multipartBody{
		file:        tmp,
		size:        size,
		fileSize:    fileSize,
		sha256:      hex.EncodeToString(hash.Sum(nil)),
		fileSHA256:  hex.EncodeToString(rawHash.Sum(nil)),
		contentType: mw.FormDataContentType(),
	}, nil
}
