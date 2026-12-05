package store

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const InlinePayloadLimit = 16 * 1024 // 16 KiB spill threshold

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

type blobEnvelope struct {
	BlobRef     string `json:"__flow_blob"`
	Size        int    `json:"size"`
	ContentType string `json:"content_type,omitempty"`
}

// BlobDir returns the directory holding content-addressed compressed blobs.
func (s *Store) BlobDir() string {
	return filepath.Join(s.dataDir, "blobs")
}

// PutBlob writes data compressed with gzip to data/blobs/<sha256>.gz atomically.
func (s *Store) PutBlob(contentType string, data []byte) (string, error) {
	if err := os.MkdirAll(s.BlobDir(), 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	ref := hex.EncodeToString(sum[:])
	dst := filepath.Join(s.BlobDir(), ref+".gz")
	if _, err := os.Stat(dst); err == nil {
		return "blob:" + ref, nil
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(data); err != nil {
		return "", err
	}
	if err := gw.Close(); err != nil {
		return "", err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	// Also store tiny sidecar content-type if non-default.
	if contentType != "" && contentType != "application/json" {
		_ = os.WriteFile(filepath.Join(s.BlobDir(), ref+".ct"), []byte(contentType), 0o600)
	}
	return "blob:" + ref, nil
}

// GetBlob reads a previously stored blob by ref ("blob:<sha256>" or "<sha256>").
func (s *Store) GetBlob(ref string) ([]byte, string, error) {
	hash := strings.TrimPrefix(ref, "blob:")
	if !sha256Hex.MatchString(hash) {
		return nil, "", fmt.Errorf("invalid blob ref %q", ref)
	}
	raw, err := os.ReadFile(filepath.Join(s.BlobDir(), hash+".gz"))
	if err != nil {
		return nil, "", err
	}
	gr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	defer gr.Close()
	data, err := io.ReadAll(io.LimitReader(gr, 32<<20))
	if err != nil {
		return nil, "", err
	}
	ct := "application/json"
	if b, err := os.ReadFile(filepath.Join(s.BlobDir(), hash+".ct")); err == nil && len(b) > 0 {
		ct = string(b)
	}
	return data, ct, nil
}

// SpillPayload stores JSON inline if <= 16 KiB, or spills to a compressed blob file.
func (s *Store) SpillPayload(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	if len(raw) <= InlinePayloadLimit {
		return string(raw), nil
	}
	ref, err := s.PutBlob("application/json", raw)
	if err != nil {
		return "", err
	}
	env, err := json.Marshal(blobEnvelope{
		BlobRef:     ref,
		Size:        len(raw),
		ContentType: "application/json",
	})
	if err != nil {
		return "", err
	}
	return string(env), nil
}

// HydratePayload transparently resolves a spilled blob envelope back to JSON.
func (s *Store) HydratePayload(stored string) (json.RawMessage, error) {
	if stored == "" {
		return nil, nil
	}
	if strings.Contains(stored, `"__flow_blob"`) {
		var env blobEnvelope
		if err := json.Unmarshal([]byte(stored), &env); err == nil && env.BlobRef != "" {
			data, _, err := s.GetBlob(env.BlobRef)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return json.RawMessage(`{"_pruned":true}`), nil
				}
				return nil, err
			}
			return json.RawMessage(data), nil
		}
	}
	return json.RawMessage(stored), nil
}
