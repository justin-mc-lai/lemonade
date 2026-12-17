package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Cache stores only last-known view models and drafts. It never stores
// terminal bodies, credentials, or raw protocol errors.
type Cache struct {
	mu     sync.Mutex
	path   string
	view   *WorkbenchView
	stale  bool
	drafts map[string]string
}

func NewCache(path string) *Cache {
	return &Cache{path: path, drafts: map[string]string{}}
}

func (c *Cache) Load() *WorkbenchView {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.view != nil {
		return cloneWorkbench(c.view)
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return nil
	}
	var v WorkbenchView
	if err := json.Unmarshal(data, &v); err != nil {
		return nil
	}
	c.view = &v
	c.stale = true
	return cloneWorkbench(&v)
}

func (c *Cache) Save(v *WorkbenchView) error {
	if v == nil {
		return nil
	}
	view := safeView(v)
	data, err := json.MarshalIndent(view, "", "  ")
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if dir := filepath.Dir(c.path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(c.path, data, 0o600); err != nil {
		return err
	}
	c.view = view
	c.stale = false
	return nil
}

func (c *Cache) SetDraft(key, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drafts[key] = text
}

func (c *Cache) Draft(key string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.drafts[key]
}

func safeView(v *WorkbenchView) *WorkbenchView {
	c := cloneWorkbench(v)
	for i := range c.Nodes {
		for j := range c.Nodes[i].Sessions {
			c.Nodes[i].Sessions[j].Summary = ""
		}
	}
	c.Diagnostics.ReasonCode = RedactDiagnostics(c.Diagnostics.ReasonCode)
	c.Diagnostics.EndpointHint = RedactDiagnostics(c.Diagnostics.EndpointHint)
	return c
}
