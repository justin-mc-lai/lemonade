package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/workspace"
)

// workspaceAssembly is the daemon-side boundary model for workspace flags. It
// contains no secrets and is translated into runtime.Config after validation.
type workspaceAssembly struct {
	WorkspaceRoot     string
	GitPath           string
	RepoSources       map[string]workspace.RepoSource
	UserCheckoutPaths []string
}

type workspaceConfigFile struct {
	WorkspaceRoot     string            `json:"workspace_root,omitempty"`
	GitBin            string            `json:"git_bin,omitempty"`
	RepoSources       []repoSourceEntry `json:"repo_sources,omitempty"`
	UserCheckoutPaths []string          `json:"user_checkout_paths,omitempty"`
}

type repoSourceEntry struct {
	RepoID string `json:"repo_id"`
	Path   string `json:"path"`
}

// parseRepoSourceFlag accepts repo_id=/absolute/path and is repeatable.
func parseRepoSourceFlag(v string) (string, workspace.RepoSource, error) {
	repoID, path, ok := strings.Cut(v, "=")
	if !ok || repoID == "" || path == "" {
		return "", workspace.RepoSource{}, domain.Err(domain.CodeInvalidPayload)
	}
	return repoID, workspace.RepoSource{RepoID: repoID, Path: path}, nil
}

func loadWorkspaceConfigFile(path string) (workspaceConfigFile, error) {
	var cfg workspaceConfigFile
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg, domain.Err(domain.CodeInvalidPayload)
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, domain.Err(domain.CodeInvalidPayload)
	}
	return cfg, nil
}

// buildWorkspaceAssembly validates CLI/config input at the boundary. The
// runtime and workspace packages own deeper symlink and git checks; the daemon
// only guarantees absolute paths and a lexical containment boundary here.
func buildWorkspaceAssembly(workspaceRoot, gitBin, configFile string, repoFlags, checkoutFlags []string, dataDir, nodeID string) (workspaceAssembly, error) {
	assembly := workspaceAssembly{
		WorkspaceRoot: workspaceRoot,
		GitPath:       gitBin,
		RepoSources:   make(map[string]workspace.RepoSource),
	}
	if configFile != "" {
		fc, err := loadWorkspaceConfigFile(configFile)
		if err != nil {
			return assembly, err
		}
		if assembly.WorkspaceRoot == "" {
			assembly.WorkspaceRoot = fc.WorkspaceRoot
		}
		if assembly.GitPath == "" || assembly.GitPath == workspace.DefaultGitPath {
			if fc.GitBin != "" {
				assembly.GitPath = fc.GitBin
			}
		}
		for _, src := range fc.RepoSources {
			if src.RepoID == "" || src.Path == "" {
				return assembly, domain.Err(domain.CodeInvalidPayload)
			}
			assembly.RepoSources[src.RepoID] = workspace.RepoSource{RepoID: src.RepoID, Path: src.Path}
		}
		assembly.UserCheckoutPaths = append(assembly.UserCheckoutPaths, fc.UserCheckoutPaths...)
	}
	for _, v := range repoFlags {
		repoID, src, err := parseRepoSourceFlag(v)
		if err != nil {
			return assembly, err
		}
		assembly.RepoSources[repoID] = src
	}
	assembly.UserCheckoutPaths = append(assembly.UserCheckoutPaths, checkoutFlags...)

	if assembly.WorkspaceRoot == "" {
		assembly.WorkspaceRoot = filepath.Join(dataDir, "workspaces", nodeID)
	}
	if !filepath.IsAbs(assembly.WorkspaceRoot) {
		return assembly, domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	assembly.WorkspaceRoot = filepath.Clean(assembly.WorkspaceRoot)
	if assembly.GitPath == "" {
		assembly.GitPath = workspace.DefaultGitPath
	}
	if strings.ContainsAny(assembly.GitPath, "\x00\n\r") {
		return assembly, domain.Err(domain.CodeInvalidPayload)
	}

	for _, p := range assembly.UserCheckoutPaths {
		if !filepath.IsAbs(p) {
			return assembly, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
	}
	for repoID, src := range assembly.RepoSources {
		if src.RepoID != "" && src.RepoID != repoID {
			return assembly, domain.Err(domain.CodeInvalidPayload)
		}
		cleanSrc := filepath.Clean(src.Path)
		if !filepath.IsAbs(cleanSrc) {
			return assembly, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		rel, err := filepath.Rel(assembly.WorkspaceRoot, cleanSrc)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return assembly, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		src.RepoID = repoID
		src.Path = cleanSrc
		assembly.RepoSources[repoID] = src
	}
	return assembly, nil
}
