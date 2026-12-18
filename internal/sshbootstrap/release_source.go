package sshbootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReleaseArtifact is the fetched, not-yet-verified release channel payload.
// Verification against the configured pinned Ed25519 release key happens in
// the bootstrap flow before any plan is marked verified or transferred.
type ReleaseArtifact struct {
	Signed  SignedManifest
	Payload []byte
}

// ReleaseSource supplies the signed release manifest and artifact bytes. The
// only trusted input is the separately configured pinned release public key.
type ReleaseSource interface {
	Fetch(ctx context.Context) (*ReleaseArtifact, error)
}

// ChannelReleaseSource reads a release-channel JSON document from a local
// file path or an http(s) URL. The document carries the signed manifest and
// either an artifact_path (relative paths resolve against a local manifest) or
// an artifact_url (http(s) or file path).
type ChannelReleaseSource struct {
	ManifestPath string
	Client       *http.Client
	MaxArtifact  int64
}

const (
	defaultMaxManifest = 1 << 20
	defaultMaxArtifact = 512 << 20
)

type channelDocument struct {
	Manifest     ArtifactManifest `json:"manifest"`
	Signature    []byte           `json:"signature"`
	ArtifactPath string           `json:"artifact_path,omitempty"`
	ArtifactURL  string           `json:"artifact_url,omitempty"`
}

func (s *ChannelReleaseSource) Fetch(ctx context.Context) (*ReleaseArtifact, error) {
	if s == nil || strings.TrimSpace(s.ManifestPath) == "" {
		return nil, fail(CodeArtifactSignatureInvalid, "release_source")
	}
	docBytes, err := s.readManifest(ctx)
	if err != nil {
		return nil, fail(CodeArtifactSignatureInvalid, "release_source")
	}
	var doc channelDocument
	if err := json.Unmarshal(docBytes, &doc); err != nil {
		return nil, fail(CodeArtifactSignatureInvalid, "release_source")
	}
	var payload []byte
	switch {
	case doc.ArtifactURL != "":
		payload, err = s.readArtifactURL(ctx, doc.ArtifactURL)
	case doc.ArtifactPath != "":
		payload, err = s.readArtifactPath(doc.ArtifactPath)
	default:
		err = fmt.Errorf("missing artifact location")
	}
	if err != nil {
		return nil, fail(CodeArtifactChecksumMismatch, "release_source")
	}
	return &ReleaseArtifact{
		Signed:  SignedManifest{Manifest: doc.Manifest, Signature: doc.Signature},
		Payload: payload,
	}, nil
}

func (s *ChannelReleaseSource) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (s *ChannelReleaseSource) maxArtifact() int64 {
	if s.MaxArtifact > 0 {
		return s.MaxArtifact
	}
	return defaultMaxArtifact
}

func isHTTPURL(v string) bool {
	return strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://")
}

func (s *ChannelReleaseSource) readManifest(ctx context.Context) ([]byte, error) {
	if isHTTPURL(s.ManifestPath) {
		return s.fetchHTTP(ctx, s.ManifestPath, defaultMaxManifest)
	}
	p, err := localPath(strings.TrimPrefix(s.ManifestPath, "file://"))
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if len(b) > defaultMaxManifest {
		return nil, fmt.Errorf("manifest too large")
	}
	return b, nil
}

func (s *ChannelReleaseSource) readArtifactURL(ctx context.Context, raw string) ([]byte, error) {
	if isHTTPURL(raw) {
		return s.fetchHTTP(ctx, raw, s.maxArtifact())
	}
	if strings.HasPrefix(raw, "file://") {
		return s.readArtifactPath(strings.TrimPrefix(raw, "file://"))
	}
	if strings.Contains(raw, "://") {
		return nil, fmt.Errorf("unsupported artifact scheme")
	}
	return s.readArtifactPath(raw)
}

func (s *ChannelReleaseSource) readArtifactPath(raw string) ([]byte, error) {
	p, err := localPath(raw)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p) {
		if isHTTPURL(s.ManifestPath) {
			return nil, fmt.Errorf("relative artifact path for remote manifest")
		}
		base, err := localPath(strings.TrimPrefix(s.ManifestPath, "file://"))
		if err != nil {
			return nil, err
		}
		p = filepath.Join(filepath.Dir(base), p)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, s.maxArtifact())
}

func (s *ChannelReleaseSource) fetchHTTP(ctx context.Context, raw string, max int64) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("invalid release URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release HTTP %d", resp.StatusCode)
	}
	return readLimited(resp.Body, max)
}

func readLimited(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("artifact too large")
	}
	return b, nil
}

func localPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("invalid path")
	}
	return raw, nil
}
