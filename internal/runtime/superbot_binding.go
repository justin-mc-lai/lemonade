package runtime

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type sbDraftBinding struct {
	Mode        string `json:"mode"`
	GoalID      string `json:"goal_id"`
	DraftRunSeq int    `json:"draft_run_seq"`
}

type sbAttemptBinding struct {
	Mode      string `json:"mode"`
	SpecID    string `json:"spec_id"`
	AttemptID string `json:"attempt_id"`
	RepoID    string `json:"repo_id"`
}

type sbSessionBinding struct {
	Mode           string `json:"mode"`
	Sandbox        string `json:"sandbox"`
	ApprovalPolicy string `json:"approval_policy"`
}

func validSessionSandbox(v string) bool {
	switch v {
	case "read-only", "workspace-write", "danger-full-access":
		return true
	}
	return false
}

func validSessionApprovalPolicy(v string) bool {
	switch v {
	case "on-request", "never":
		return true
	}
	return false
}

func rootNoSymlink(root string) error {
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return domain.Err(domain.CodeInvalidState)
	}
	return nil
}

func safePathSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func ensureDirNoSymlink(root, dir string, mode os.FileMode) error {
	if !withinRoot(root, dir) {
		return domain.Err(domain.CodeInvalidState)
	}
	rel, _ := filepath.Rel(root, dir)
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return domain.Err(domain.CodeInvalidState)
			}
			if !info.IsDir() {
				return domain.Err(domain.CodeInvalidState)
			}
			continue
		}
		if !os.IsNotExist(err) {
			return domain.Err(domain.CodeInvalidState)
		}
		if err := os.Mkdir(cur, mode); err != nil {
			return domain.Err(domain.CodeInvalidState)
		}
	}
	return nil
}

// resolveSuperbotScenario implements the frozen node-side session.start
// binding rules. Raw scenarios without lemonade_workspace pass through
// unchanged to preserve change 1-9 behavior. Returns the effective scenario
// bytes and the draft sandbox directory (when applicable).
func (n *Node) resolveSuperbotScenario(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, raw []byte) ([]byte, string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, "", nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return raw, "", nil
	}
	bindRaw, ok := top["lemonade_workspace"]
	if !ok {
		return raw, "", nil
	}
	var modeProbe struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(bindRaw, &modeProbe); err != nil {
		return nil, "", domain.Err(domain.CodeInvalidPayload)
	}
	if c, ok := top["cwd"]; ok {
		var cwd string
		if err := json.Unmarshal(c, &cwd); err != nil || strings.TrimSpace(cwd) != "" {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
	}
	root := filepath.Clean(n.cfg.WorkspaceRoot)
	if root == "" || !filepath.IsAbs(root) {
		return nil, "", domain.Err(domain.CodeInvalidState)
	}
	var effectiveCwd string
	sandbox := "workspace-write"
	approvalPolicy := "on-request"
	switch modeProbe.Mode {
	case "session", "observed":
		if err := rootNoSymlink(root); err != nil {
			return nil, "", err
		}
		var b sbSessionBinding
		if err := strictBinding(bindRaw, &b); err != nil {
			return nil, "", err
		}
		if b.Mode != modeProbe.Mode {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
		if b.Sandbox == "" {
			b.Sandbox = "workspace-write"
		}
		if b.ApprovalPolicy == "" {
			b.ApprovalPolicy = "on-request"
		}
		if !validSessionSandbox(b.Sandbox) || !validSessionApprovalPolicy(b.ApprovalPolicy) {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
		spaceShort := workspaceSpaceShort(env.SpaceID)
		if !safePathSegment(spaceShort) || !safePathSegment(env.CommandID) {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
		dir := filepath.Join(root, "sessions", spaceShort, env.CommandID)
		if err := ensureDirNoSymlink(root, dir, 0o700); err != nil {
			return nil, "", err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		effectiveCwd = dir
		sandbox = b.Sandbox
		approvalPolicy = b.ApprovalPolicy
	case "draft":
		var b sbDraftBinding
		if err := strictBinding(bindRaw, &b); err != nil {
			return nil, "", err
		}
		if b.GoalID == "" || b.DraftRunSeq <= 0 || !safePathSegment(b.GoalID) {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
		spaceShort := workspaceSpaceShort(env.SpaceID)
		if !safePathSegment(spaceShort) {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
		dir := filepath.Join(root, "drafts", spaceShort, b.GoalID, intToStr(b.DraftRunSeq))
		if err := ensureDirNoSymlink(root, dir, 0o700); err != nil {
			return nil, "", err
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		effectiveCwd = dir
		sandbox = "read-only"
	case "attempt":
		var b sbAttemptBinding
		if err := strictBinding(bindRaw, &b); err != nil {
			return nil, "", err
		}
		if b.SpecID == "" || b.AttemptID == "" || b.RepoID == "" {
			return nil, "", domain.Err(domain.CodeInvalidPayload)
		}
		var encoded []byte
		err := tx.QueryRowContext(ctx, `SELECT encoded FROM workspace_resolutions WHERE spec_id=? AND attempt_id=?`, b.SpecID, b.AttemptID).Scan(&encoded)
		if err == sql.ErrNoRows {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		if err != nil {
			return nil, "", err
		}
		resolved, derr := domain.DecodeResolvedWorkspace(encoded)
		if derr != nil || resolved.SpecID != b.SpecID || resolved.AttemptID != b.AttemptID {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		var wtPath string
		var wtID string
		for _, w := range resolved.Worktrees {
			if w.RepositoryID == b.RepoID {
				wtPath = w.Path
				wtID = w.WorktreeID
				if w.Status != domain.WorktreeStatusReady {
					return nil, "", domain.Err(domain.CodeInvalidState)
				}
				break
			}
		}
		if wtPath == "" || wtID == "" {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		// Verify node-local worktree row is still ready and not cleaned.
		var dbPath, dbStatus string
		var cleaned int
		err = tx.QueryRowContext(ctx, `SELECT path, status, cleaned FROM worktrees WHERE worktree_id=? AND attempt_id=? AND repo_id=?`, wtID, b.AttemptID, b.RepoID).Scan(&dbPath, &dbStatus, &cleaned)
		if err == sql.ErrNoRows {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		if err != nil {
			return nil, "", err
		}
		abs := filepath.Clean(dbPath)
		if dbStatus != domain.WorktreeStatusReady || cleaned != 0 || dbPath != wtPath || !filepath.IsAbs(abs) {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		canonRoot, rerr := filepath.EvalSymlinks(root)
		canonAbs, aerr := filepath.EvalSymlinks(abs)
		if rerr != nil || aerr != nil || !withinRoot(canonRoot, canonAbs) {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		info, lerr := os.Lstat(abs)
		if lerr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, "", domain.Err(domain.CodeInvalidState)
		}
		effectiveCwd = abs
		sandbox = "workspace-write"
	default:
		return nil, "", domain.Err(domain.CodeInvalidPayload)
	}
	eff := map[string]json.RawMessage{}
	for k, v := range top {
		if k == "cwd" || k == "approval_policy" || k == "sandbox" {
			continue
		}
		eff[k] = v
	}
	cwdJSON, _ := json.Marshal(effectiveCwd)
	apJSON, _ := json.Marshal(approvalPolicy)
	sbJSON, _ := json.Marshal(sandbox)
	eff["cwd"] = cwdJSON
	eff["approval_policy"] = apJSON
	eff["sandbox"] = sbJSON
	out, err := json.Marshal(eff)
	if err != nil {
		return nil, "", domain.Err(domain.CodeInvalidPayload)
	}
	return out, effectiveCwd, nil
}

func strictBinding(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [32]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (n *Node) cleanupDraftSandbox(rawConfig []byte) {
	if len(rawConfig) == 0 {
		return
	}
	var cfg struct {
		Cwd               string          `json:"cwd"`
		LemonadeWorkspace json.RawMessage `json:"lemonade_workspace"`
	}
	if err := json.Unmarshal(rawConfig, &cfg); err != nil || cfg.Cwd == "" || len(cfg.LemonadeWorkspace) == 0 {
		return
	}
	var probe struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(cfg.LemonadeWorkspace, &probe); err != nil {
		return
	}
	var base string
	switch probe.Mode {
	case "draft":
		base = "drafts"
	case "session", "observed":
		base = "sessions"
	default:
		return
	}
	root := filepath.Clean(filepath.Join(n.cfg.WorkspaceRoot, base))
	dir := filepath.Clean(cfg.Cwd)
	if !withinRoot(root, dir) || dir == root {
		return
	}
	// Remove only an empty sandbox directory; non-empty directories are kept.
	if err := os.Remove(dir); err != nil {
		return
	}
	if probe.Mode == "session" || probe.Mode == "observed" {
		// Best-effort removal of the now-empty per-space parent.
		parent := filepath.Dir(dir)
		if withinRoot(root, parent) && parent != root {
			_ = os.Remove(parent)
		}
	}
}
