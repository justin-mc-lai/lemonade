// Package evidence collects delivery evidence from real git worktrees and
// test commands. It is node-side logic: the control plane only ever sees the
// resulting bundle of references and digests, never raw secrets or logs.
package evidence

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// CollectorConfig describes one repository to collect evidence from.
type CollectorConfig struct {
	RepoID           string
	Dir              string
	BaseSHA          string
	HeadSHA          string
	TestCommands     []string
	CheckpointRefs   []string
	Generator        string
}

// Collected holds raw artifacts and the bundle summary. Raw artifacts are kept
// on the node; callers persist only Bundle into the control plane.
type Collected struct {
	Bundle   domain.EvidenceBundleShape
	Artifacts map[string][]byte
}

// Collect runs real git and test commands. Failure facts are recorded as-is;
// this function never converts a failed command into success.
func Collect(cfg CollectorConfig, bundleID, ticketID, attemptID string, now time.Time) (*Collected, error) {
	if cfg.Dir == "" || cfg.BaseSHA == "" || cfg.HeadSHA == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	artifacts := map[string][]byte{}
	bundle := domain.EvidenceBundleShape{
		BundleID: bundleID, TicketID: ticketID, AttemptID: attemptID,
		GeneratedAt: now.UnixMilli(), Generator: cfg.Generator, State: domain.BundleReady,
		CommitEvidence: []domain.CommitEvidence{}, DiffEvidence: []domain.DiffEvidence{},
		TestEvidence: []domain.TestEvidence{}, RiskEvidence: []domain.RiskEvidence{},
		CheckpointRefs: append([]string{}, cfg.CheckpointRefs...), Unresolved: []domain.UnresolvedItem{},
		Integrity: domain.EvidenceIntegrity{ArtifactDigests: map[string]string{}, CollectedBy: cfg.Generator, VerifiedAt: now.UnixMilli()},
	}

	statusCmd := "git status --porcelain"
	statusOut, _, statusErr := runIn(cfg.Dir, "git", "status", "--porcelain")
	if statusErr != nil {
		addRisk(&bundle, "command_failed", "git status failed: "+statusErr.Error(), "high")
	}
	statusRef := artifactRef(bundleID, cfg.RepoID+"-status")
	artifacts[statusRef] = statusOut
	bundle.Integrity.ArtifactDigests[statusRef] = digest(statusOut)
	if strings.TrimSpace(string(statusOut)) != "" {
		addRisk(&bundle, "dirty_workspace", "command: "+statusCmd+"; uncommitted changes in "+cfg.RepoID, "high")
	}

	logCmd := fmt.Sprintf("git log %s..%s", cfg.BaseSHA, cfg.HeadSHA)
	logOut, logCode, logErr := runIn(cfg.Dir, "git", "log", cfg.BaseSHA+".."+cfg.HeadSHA)
	if logErr != nil {
		addRisk(&bundle, "command_failed", "git log failed: "+logErr.Error(), "high")
	}
	logRef := artifactRef(bundleID, cfg.RepoID+"-log")
	artifacts[logRef] = logOut
	bundle.Integrity.ArtifactDigests[logRef] = digest(logOut)
	bundle.CommitEvidence = append(bundle.CommitEvidence, domain.CommitEvidence{
		RepoID: cfg.RepoID, BaseSHA: cfg.BaseSHA, HeadSHA: cfg.HeadSHA,
		Command: logCmd, ExitCode: logCode, OutputRef: logRef, CapturedAt: now.UnixMilli(),
	})

	diffCmd := fmt.Sprintf("git diff %s..%s", cfg.BaseSHA, cfg.HeadSHA)
	diffOut, diffCode, diffErr := runIn(cfg.Dir, "git", "diff", cfg.BaseSHA+".."+cfg.HeadSHA)
	if diffErr != nil {
		addRisk(&bundle, "command_failed", "git diff failed: "+diffErr.Error(), "high")
	}
	diffRef := artifactRef(bundleID, cfg.RepoID+"-diff")
	artifacts[diffRef] = diffOut
	bundle.Integrity.ArtifactDigests[diffRef] = digest(diffOut)
	bundle.DiffEvidence = append(bundle.DiffEvidence, domain.DiffEvidence{
		RepoID: cfg.RepoID, BaseSHA: cfg.BaseSHA, HeadSHA: cfg.HeadSHA,
		Command: diffCmd, ExitCode: diffCode, OutputRef: diffRef,
		StatsRef: addArtifact(artifacts, &bundle, artifactRef(bundleID, cfg.RepoID+"-diffstat"), diffStat(diffOut)),
		CapturedAt: now.UnixMilli(),
	})

	for i, command := range cfg.TestCommands {
		start := time.Now()
		parts := strings.Fields(command)
		if len(parts) == 0 {
			continue
		}
		out, code, err := runIn(cfg.Dir, parts[0], parts[1:]...)
		finished := time.Now()
		ref := artifactRef(bundleID, cfg.RepoID+fmt.Sprintf("-test-%d", i))
		artifacts[ref] = out
		bundle.Integrity.ArtifactDigests[ref] = digest(out)
		status := "failed"
		if err == nil && code == 0 {
			status = "passed"
		} else {
			addRisk(&bundle, fmt.Sprintf("test_failed_%d", i), "test command failed: "+command, "high")
		}
		bundle.TestEvidence = append(bundle.TestEvidence, domain.TestEvidence{
			SuiteID: fmt.Sprintf("suite-%d", i), Command: command, ExitCode: code,
			OutputRef: ref, StartedAt: start.UnixMilli(), FinishedAt: finished.UnixMilli(), Status: status,
		})
	}

	bundle.Integrity.BundleDigest = digestBundle(&bundle)
	return &Collected{Bundle: bundle, Artifacts: artifacts}, nil
}

func runIn(dir, name string, args ...string) ([]byte, int, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	// Never inherit a model key or provider credential into evidence commands.
	cmd.Env = filteredEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return out, ee.ExitCode(), nil
		}
		return out, -1, err
	}
	return out, 0, nil
}

func filteredEnv(env []string) []string {
	blocked := []string{"_API_KEY", "_TOKEN", "API_KEY", "ACCESS_TOKEN", "OAUTH_TOKEN"}
	out := make([]string, 0, len(env))
	for _, e := range env {
		key := strings.SplitN(e, "=", 2)[0]
		upper := strings.ToUpper(key)
		drop := false
		for _, b := range blocked {
			if strings.Contains(upper, b) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, e)
		}
	}
	return out
}

func artifactRef(bundleID, name string) string {
	return "artifact://" + bundleID + "/" + name
}

func addArtifact(artifacts map[string][]byte, bundle *domain.EvidenceBundleShape, ref string, content []byte) string {
	artifacts[ref] = content
	bundle.Integrity.ArtifactDigests[ref] = digest(content)
	return ref
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func digestBundle(b *domain.EvidenceBundleShape) string {
	// Digest the bundle without the digest field itself. Raw artifacts are
	// represented by their refs and per-artifact digests.
	bundleCopy := *b
	bundleCopy.Integrity.BundleDigest = ""
	sum := sha256.Sum256([]byte(fmt.Sprintf("%+v", bundleCopy)))
	return hex.EncodeToString(sum[:])
}

func diffStat(diff []byte) []byte {
	lines := strings.Split(string(diff), "\n")
	added, removed := 0, 0
	for _, line := range lines {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		}
		if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return []byte(fmt.Sprintf("added=%d removed=%d\n", added, removed))
}

func addRisk(bundle *domain.EvidenceBundleShape, id, text, severity string) {
	for _, r := range bundle.RiskEvidence {
		if r.RiskID == id {
			return
		}
	}
	bundle.RiskEvidence = append(bundle.RiskEvidence, domain.RiskEvidence{
		RiskID: id + "_" + digest([]byte(text))[:8], Text: text, Severity: severity,
	})
}

// DigestBundle computes the bundle digest over all fields except the digest
// itself. It is exported so node-side multi-repo collection can finalize a
// merged bundle.
func DigestBundle(b *domain.EvidenceBundleShape) string {
	copyBundle := *b
	copyBundle.Integrity.BundleDigest = ""
	sum := sha256.Sum256([]byte(fmt.Sprintf("%+v", copyBundle)))
	return hex.EncodeToString(sum[:])
}
