// Shared view model mirror. Generated from the Go contract in
// frontend/desktop/backend/types.go by scripts/generate-types.sh.
export type Status =
  | 'loading' | 'empty' | 'offline' | 'in_progress'
  | 'success' | 'failure' | 'stale' | 'unsupported';

export interface StatusText {
  status: Status;
  label: string;
  icon: string;
  meaning: string;
}

export type ConnectionStatus =
  | 'direct_lan' | 'tailscale' | 'relay' | 'offline' | 'unknown';

export type ControlPlaneStatus =
  | 'online' | 'degraded_offline' | 'reconnecting';

export type Freshness = 'fresh' | 'stale' | 'offline';

// Legacy alias retained for existing views; new code uses ConnectionStatus.
export type Connection = 'lan' | 'relay' | 'offline' | 'unknown';

export interface NextAction {
  id: string;
  kind: string;
  label: string;
  target: string;
  enabled: boolean;
  reason_code?: string;
}

export interface Diagnostics {
  connection_path?: string;
  endpoint_hint?: string;
  key_fingerprint?: string;
  protocol_status?: string;
  reason_code?: string;
  worktree_summary?: string;
}

export interface AgentView {
  name: string;
  available: boolean;
  status: Status;
  model_labels: string[];
  capabilities: string[];
  unavailable_reason?: string;
}

export interface SessionView {
  session_id: string;
  adapter: string;
  model_label: string;
  state: string;
  capabilities: string[];
  is_observed: boolean;
  summary: string;
  node_id: string;
  updated_at: string;
  capability_notes?: string[];
}

export interface NodeView {
  display_name: string;
  connection: Connection;
  last_seen: string;
  reachable: boolean;
  agents: AgentView[];
  sessions: SessionView[];
}

export interface WorkbenchView {
  generated_at: string;
  freshness: Status;
  last_observed_at?: string;
  goal: string;
  progress: string;
  risk: string;
  next_action: NextAction;
  nodes: NodeView[];
  status: StatusText;
  diagnostics?: Diagnostics;
}

export interface SessionDetailView {
  session: SessionView;
  terminal: { lines: { cursor: string; text: string }[]; next_cursor?: string; status?: Status; note?: string };
  file_tree: { path: string; is_dir: boolean; status?: string }[];
  file_tree_status?: Status;
  file_tree_note?: string;
  diff_preview: { status: Status; hunks?: { path: string; summary: string; content?: string }[] };
  approvals: { approval_id: string; action_summary: string; status: string; allowed: string[]; expires_at?: string }[];
  capabilities: string[];
  diagnostics?: Diagnostics;
}

// Add-machine flow view mirrors frontend/desktop/backend/ssh_bootstrap.go.
export interface PlanView {
  artifact_name: string;
  artifact_version: string;
  artifact_sha256: string;
  artifact_platform: string;
  artifact_arch: string;
  signature_state: string;
  existing_daemon_version: string;
  os: string;
  arch: string;
  run_user: string;
  sudo_required: boolean;
  service_mode: string;
  disk_ok: boolean;
  network_paths: string[];
  writes: string[];
  service_changes: string[];
  rollback: string;
  uninstall: string;
  plan_digest: string;
}

export interface ErrorView {
  code: string;
  title: string;
  what_happened: string;
  kept: string;
  next_action: NextAction;
}

export interface AddMachineView {
  step: string;
  title: string;
  machines: string[];
  manual_input: boolean;
  alias_list_error?: string;
  plan?: PlanView;
  status: StatusText;
  progress: string;
  risk: string;
  next_action: NextAction;
  error?: ErrorView;
  decision_count: number;
  new_concepts: number;
  diagnostics?: Diagnostics;
}
