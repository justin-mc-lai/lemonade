package sshbootstrap

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
)

// SignatureState values displayed in the plan.
const (
	SignatureVerified   = "verified"
	SignatureInvalid    = "invalid"
	SignatureUnverified = "unverified"
)

// builtinReleasePublicKeyHex is the release trust anchor compiled into every
// desktop and daemon binary. It is literal source, not configuration: no
// config file, CLI flag, environment variable, or remote input can replace it.
// The matching private key is the development release key used by the E2E
// harness; production releases rotate it only in an app-signed binary update.
const builtinReleasePublicKeyHex = "5e81b68fd13363c2b97610cf98c5c90431f4201c9a2a1f6a1754d40823dc274c"

// PinnedReleasePublicKey returns a copy of the compiled-in release trust anchor.
func PinnedReleasePublicKey() ed25519.PublicKey {
	pub, err := hex.DecodeString(builtinReleasePublicKeyHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		panic("sshbootstrap: invalid compiled-in release public key")
	}
	return ed25519.PublicKey(pub)
}

// ArtifactManifest is the canonical signed payload. The pinned release public
// key is the only trust anchor; it is compiled into the application, never
// supplied by remote input or runtime config.
type ArtifactManifest struct {
	SchemaVersion uint32 `json:"schema_version"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	SHA256        string `json:"sha256"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch"`
}

// canonicalBytes is the exact payload covered by the release signature.
func (m ArtifactManifest) canonicalBytes() ([]byte, error) {
	return json.Marshal(struct {
		SchemaVersion uint32 `json:"schema_version"`
		Name          string `json:"name"`
		Version       string `json:"version"`
		SHA256        string `json:"sha256"`
		Platform      string `json:"platform"`
		Arch          string `json:"arch"`
	}{m.SchemaVersion, m.Name, m.Version, m.SHA256, m.Platform, m.Arch})
}

// SignedManifest is the on-wire form from the release channel.
type SignedManifest struct {
	Manifest  ArtifactManifest `json:"manifest"`
	Signature []byte           `json:"signature"`
}

// ArtifactVerifier verifies both the release signature and the downloaded
// package digest. The public key is fixed at construction time.
type ArtifactVerifier struct {
	releasePublic ed25519.PublicKey
}

func NewArtifactVerifier() (*ArtifactVerifier, error) {
	releasePublic := PinnedReleasePublicKey()
	return &ArtifactVerifier{releasePublic: ed25519.PublicKey(append([]byte(nil), releasePublic...))}, nil
}

// VerifyManifest checks the Ed25519 signature over the canonical payload.
func (v *ArtifactVerifier) VerifyManifest(s SignedManifest) error {
	b, err := s.Manifest.canonicalBytes()
	if err != nil {
		return fail(CodeArtifactSignatureInvalid, "manifest_encoding")
	}
	if !ed25519.Verify(v.releasePublic, b, s.Signature) {
		return fail(CodeArtifactSignatureInvalid, "manifest_signature")
	}
	if s.Manifest.Name == "" || s.Manifest.Version == "" || s.Manifest.SHA256 == "" || s.Manifest.Platform == "" || s.Manifest.Arch == "" {
		return fail(CodeArtifactSignatureInvalid, "manifest_fields")
	}
	return nil
}

// VerifyPackage checks the downloaded bytes against the signed digest.
func (v *ArtifactVerifier) VerifyPackage(s SignedManifest, payload []byte) error {
	if err := v.VerifyManifest(s); err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), s.Manifest.SHA256) {
		return fail(CodeArtifactChecksumMismatch, "package_checksum")
	}
	return nil
}

// RemoteInstaller is the boundary to the remote host. Implementations must
// execute a fixed script with argument arrays and never build shell strings
// from remote output.
type RemoteInstaller interface {
	// VerifyAndInstall performs the remote second verification and atomic
	// install. It receives the same pinned public key and signed manifest.
	VerifyAndInstall(ctx context.Context, releasePublic ed25519.PublicKey, s SignedManifest, payload []byte, plan InstallPlan) error
}

// InstallPipeline coordinates verification before any privilege escalation or
// remote write, then delegates the remote second check and atomic install.
func InstallPipeline(ctx context.Context, verifier *ArtifactVerifier, installer RemoteInstaller, s SignedManifest, payload []byte, plan InstallPlan) (*Artifact, error) {
	if plan.AcknowledgedPlanDigest == "" || plan.AcknowledgedPlanDigest != PlanDigest(plan) {
		return nil, fail(CodeArtifactSignatureInvalid, "plan_not_acknowledged")
	}
	if err := verifier.VerifyPackage(s, payload); err != nil {
		return nil, err
	}
	art := &Artifact{
		Name: s.Manifest.Name, Version: s.Manifest.Version, SHA256: s.Manifest.SHA256,
		Platform: s.Manifest.Platform, Arch: s.Manifest.Arch,
		SignatureState: SignatureVerified, ChecksumVerified: true,
	}
	if installer == nil {
		return art, nil
	}
	if err := installer.VerifyAndInstall(ctx, PinnedReleasePublicKey(), s, payload, plan); err != nil {
		return nil, err
	}
	return art, nil
}

// VerifySignedManifestFiles performs the remote-side second verification used
// by the installed artifact binary. The manifest file contains the canonical
// manifest fields, the signature file contains raw Ed25519 signature bytes,
// and payloadPath is the downloaded artifact bytes.
func VerifySignedManifestFiles(manifestPath, signaturePath, payloadPath string) error {
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return fail(CodeArtifactSignatureInvalid, "remote_manifest_read")
	}
	var manifest ArtifactManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return fail(CodeArtifactSignatureInvalid, "remote_manifest_parse")
	}
	sig, err := os.ReadFile(signaturePath)
	if err != nil {
		return fail(CodeArtifactSignatureInvalid, "remote_signature_read")
	}
	payload, err := os.ReadFile(payloadPath)
	if err != nil {
		return fail(CodeArtifactChecksumMismatch, "remote_payload_read")
	}
	verifier, err := NewArtifactVerifier()
	if err != nil {
		return fail(CodeArtifactSignatureInvalid, "remote_release_key")
	}
	return verifier.VerifyPackage(SignedManifest{Manifest: manifest, Signature: sig}, payload)
}
