package runtime

import (
	"github.com/lemonade-app/lemonade/internal/eventstore"
	"github.com/lemonade-app/lemonade/internal/store"
)

const nodeSchemaSQL = `
CREATE TABLE node_meta (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  space_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  authority_public_key BLOB NOT NULL,
  directory_seq INTEGER NOT NULL DEFAULT 0,
  auth_version INTEGER NOT NULL DEFAULT 0,
  snapshot_digest BLOB,
  snapshot_bytes BLOB,
  snapshot_signature BLOB,
  snapshot_issued_at INTEGER NOT NULL DEFAULT 0,
  valid_until INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
);

CREATE TABLE sessions (
  session_id TEXT PRIMARY KEY,
  adapter TEXT NOT NULL,
  native_session_ref TEXT NOT NULL,
  current_incarnation_id TEXT NOT NULL,
  control_epoch INTEGER NOT NULL,
  adapter_config BLOB NOT NULL DEFAULT x'',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE session_incarnations (
  incarnation_id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(session_id),
  adapter TEXT NOT NULL,
  native_session_ref TEXT NOT NULL,
  state TEXT NOT NULL,
  capabilities TEXT NOT NULL,
  created_epoch INTEGER NOT NULL,
  started_at INTEGER NOT NULL,
  ended_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX session_incarnations_session_idx ON session_incarnations(session_id);

CREATE TABLE command_inbox (
  command_id TEXT PRIMARY KEY,
  signer_id TEXT NOT NULL,
  envelope_digest TEXT NOT NULL,
  payload_hash BLOB NOT NULL,
  command_type TEXT NOT NULL,
  status TEXT NOT NULL,
  outcome TEXT NOT NULL DEFAULT '',
  reason_code TEXT NOT NULL DEFAULT '',
  result_json BLOB NOT NULL DEFAULT x'',
  session_id TEXT NOT NULL DEFAULT '',
  incarnation_id TEXT NOT NULL DEFAULT '',
  approval_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX command_inbox_session_idx ON command_inbox(session_id);

CREATE TABLE approval_requests (
  approval_id TEXT PRIMARY KEY,
  space_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  session_id TEXT NOT NULL,
  incarnation_id TEXT NOT NULL,
  control_epoch INTEGER NOT NULL,
  tool_call_id TEXT NOT NULL,
  action_kind TEXT NOT NULL,
  action_summary TEXT NOT NULL,
  canonical_action BLOB NOT NULL,
  input_hash BLOB NOT NULL,
  allowed_decisions TEXT NOT NULL,
  status TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  resolved_at INTEGER NOT NULL DEFAULT 0,
  UNIQUE (incarnation_id, control_epoch, tool_call_id)
);
CREATE INDEX approval_requests_session_idx ON approval_requests(session_id);

CREATE TABLE approval_executions (
  execution_id TEXT PRIMARY KEY,
  approval_id TEXT NOT NULL UNIQUE REFERENCES approval_requests(approval_id),
  status TEXT NOT NULL,
  result_code TEXT NOT NULL DEFAULT '',
  effect_key TEXT NOT NULL,
  output TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE fake_effects (
  effect_key TEXT PRIMARY KEY,
  tool_call_id TEXT NOT NULL,
  input_hash BLOB NOT NULL,
  applied_at INTEGER NOT NULL
);
`

// Migrations returns the node database migrations. Event tables are owned by
// internal/eventstore and embedded in the same node schema.
func Migrations() []store.Migration {
	return []store.Migration{
		{
			Version: 1,
			Name:    "node_runtime",
			SQL:     nodeSchemaSQL + eventstore.SchemaSQL,
		},
		{
			Version: 2,
			Name:    "session_observed_source_model_label",
			SQL: `ALTER TABLE sessions ADD COLUMN observed_source TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN model_label TEXT NOT NULL DEFAULT '';`,
		},
		{
			Version: 3,
			Name:    "workspace_isolation",
			SQL: `CREATE TABLE IF NOT EXISTS workspace_resolutions (
  spec_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  space_short TEXT NOT NULL,
  encoded BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (spec_id, attempt_id)
);

CREATE TABLE IF NOT EXISTS worktrees (
  worktree_id TEXT PRIMARY KEY,
  spec_id TEXT NOT NULL,
  repo_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  base_sha TEXT NOT NULL,
  head_sha TEXT NOT NULL DEFAULT '',
  tree_sha TEXT NOT NULL DEFAULT '',
  branch TEXT NOT NULL,
  path TEXT NOT NULL,
  status TEXT NOT NULL,
  clean INTEGER NOT NULL DEFAULT 1,
  conflict INTEGER NOT NULL DEFAULT 0,
  cleaned INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS worktrees_attempt_repo_idx ON worktrees(attempt_id, repo_id);

CREATE TABLE IF NOT EXISTS leases (
  lease_id TEXT PRIMARY KEY,
  worktree_id TEXT NOT NULL,
  repo_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  session_id TEXT NOT NULL,
  epoch INTEGER NOT NULL,
  state TEXT NOT NULL,
  expires_at INTEGER NOT NULL,
  checkpoint_seq INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS leases_active_worktree_idx ON leases(worktree_id) WHERE state = 'active';
CREATE INDEX IF NOT EXISTS leases_worktree_idx ON leases(worktree_id, epoch);

CREATE TABLE IF NOT EXISTS checkpoints (
  checkpoint_id TEXT PRIMARY KEY,
  worktree_id TEXT NOT NULL,
  lease_id TEXT NOT NULL,
  head_sha TEXT NOT NULL,
  tree_sha TEXT NOT NULL,
  untracked_files BLOB NOT NULL DEFAULT x'',
  event_cursor TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS checkpoints_worktree_idx ON checkpoints(worktree_id, seq);
`,
		},
		{
			Version: 4,
			Name:    "ticket_evidence",
			SQL: `CREATE TABLE IF NOT EXISTS evidence_artifacts (
  ref TEXT PRIMARY KEY,
  bundle_id TEXT NOT NULL,
  data BLOB NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS evidence_artifacts_bundle_idx ON evidence_artifacts(bundle_id);

ALTER TABLE sessions ADD COLUMN workspace_binding BLOB NOT NULL DEFAULT x'';
ALTER TABLE sessions ADD COLUMN workspace_requested_ref BLOB NOT NULL DEFAULT x'';
ALTER TABLE sessions ADD COLUMN workspace_execution_ref BLOB NOT NULL DEFAULT x'';
`,
		},
	}
}
