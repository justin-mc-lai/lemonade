package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/store"
)

const controlSchema = `
CREATE TABLE spaces (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  space_id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  authority_key_id TEXT NOT NULL,
  authority_public BLOB NOT NULL,
  authority_fingerprint TEXT NOT NULL,
  auth_version INTEGER NOT NULL,
  directory_seq INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE devices (
  device_id TEXT PRIMARY KEY,
  ed25519_public BLOB NOT NULL UNIQUE,
  x25519_public BLOB NOT NULL UNIQUE,
  role TEXT NOT NULL,
  scope_all INTEGER NOT NULL,
  scope_node_ids TEXT NOT NULL,
  status TEXT NOT NULL,
  revoked_at_version INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE invites (
  invite_id TEXT PRIMARY KEY,
  token_digest BLOB NOT NULL UNIQUE,
  role TEXT NOT NULL,
  scope_all INTEGER NOT NULL,
  scope_node_ids TEXT NOT NULL,
  status TEXT NOT NULL,
  issued_by_device_id TEXT NOT NULL,
  issued_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  revoked_at_version INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_invites_issuer ON invites(issued_by_device_id, status);

CREATE TABLE invite_claims (
  claim_id TEXT PRIMARY KEY,
  invite_id TEXT NOT NULL UNIQUE REFERENCES invites(invite_id),
  device_id TEXT NOT NULL,
  ed25519_public BLOB NOT NULL,
  x25519_public BLOB NOT NULL,
  nonce TEXT NOT NULL,
  status TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  decided_at INTEGER NOT NULL DEFAULT 0,
  decided_by_device_id TEXT NOT NULL DEFAULT ''
);

CREATE TABLE nodes (
  node_id TEXT PRIMARY KEY,
  ed25519_public BLOB NOT NULL UNIQUE,
  x25519_public BLOB NOT NULL UNIQUE,
  name TEXT NOT NULL,
  status TEXT NOT NULL,
  revoked_at_version INTEGER NOT NULL DEFAULT 0,
  registered_by_device_id TEXT NOT NULL,
  registration_digest BLOB NOT NULL,
  registered_auth_version INTEGER NOT NULL,
  registered_directory_seq INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE idempotency_ops (
  scope TEXT NOT NULL,
  idem_key TEXT NOT NULL,
  request_digest BLOB NOT NULL,
  result_digest BLOB NOT NULL,
  result_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (scope, idem_key)
);

CREATE TABLE audit_log (
  audit_id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  space_id TEXT NOT NULL,
  actor_kind TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  action TEXT NOT NULL,
  target_kind TEXT NOT NULL,
  target_id TEXT NOT NULL,
  result TEXT NOT NULL,
  reason_code TEXT NOT NULL,
  auth_version INTEGER NOT NULL,
  directory_seq INTEGER NOT NULL,
  correlation_id TEXT NOT NULL,
  detail TEXT NOT NULL
);
CREATE TRIGGER audit_log_no_update BEFORE UPDATE ON audit_log BEGIN
  SELECT RAISE(ABORT, 'audit_log_append_only');
END;
CREATE TRIGGER audit_log_no_delete BEFORE DELETE ON audit_log BEGIN
  SELECT RAISE(ABORT, 'audit_log_append_only');
END;

CREATE TABLE directory_snapshots (
  directory_seq INTEGER PRIMARY KEY,
  space_id TEXT NOT NULL,
  auth_version INTEGER NOT NULL,
  issued_at INTEGER NOT NULL,
  valid_until INTEGER NOT NULL,
  blob BLOB NOT NULL,
  signature BLOB NOT NULL,
  digest BLOB NOT NULL
);
`

func controlMigrations() []store.Migration {
	return []store.Migration{
		{Version: 1, Name: "control_init", SQL: controlSchema},
		{Version: 2, Name: "node_endpoints", SQL: `ALTER TABLE nodes ADD COLUMN endpoints_json TEXT NOT NULL DEFAULT '[]'`},
		{Version: 3, Name: "enrollment_tickets", SQL: `CREATE TABLE enrollment_tickets (
  ticket_id TEXT PRIMARY KEY,
  bootstrap_id TEXT NOT NULL UNIQUE,
  space_id TEXT NOT NULL,
  body_digest BLOB NOT NULL,
  device_tag TEXT NOT NULL,
  operator_tag TEXT NOT NULL,
  target_region TEXT NOT NULL,
  permission_ceiling TEXT NOT NULL,
  state TEXT NOT NULL,
  issued_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at INTEGER NOT NULL DEFAULT 0,
  handed_off_at INTEGER NOT NULL DEFAULT 0,
  revoked_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX idx_enrollment_tickets_space ON enrollment_tickets(space_id, state);
CREATE TABLE enrollment_bootstrap_nodes (
  bootstrap_id TEXT PRIMARY KEY,
  space_id TEXT NOT NULL,
  ticket_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  node_key_fingerprint TEXT NOT NULL,
  created_at INTEGER NOT NULL
);`},
		{Version: 4, Name: "ticket_delivery", SQL: `CREATE TABLE IF NOT EXISTS delivery_tickets (
  ticket_id TEXT PRIMARY KEY,
  space_id TEXT NOT NULL,
  state TEXT NOT NULL,
  version INTEGER NOT NULL,
  body_json TEXT NOT NULL,
  body_digest BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_delivery_tickets_space ON delivery_tickets(space_id, state);
CREATE TABLE IF NOT EXISTS delivery_attempts (
  attempt_id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  state TEXT NOT NULL,
  body_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_delivery_attempts_ticket ON delivery_attempts(ticket_id, state);
CREATE TABLE IF NOT EXISTS delivery_bundles (
  bundle_id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  attempt_id TEXT NOT NULL,
  state TEXT NOT NULL,
  body_json TEXT NOT NULL,
  body_digest BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_delivery_bundles_ticket ON delivery_bundles(ticket_id, state);
CREATE TABLE IF NOT EXISTS delivery_decisions (
  decision_id TEXT PRIMARY KEY,
  ticket_id TEXT NOT NULL,
  bundle_id TEXT NOT NULL,
  state TEXT NOT NULL,
  body_json TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_delivery_decisions_ticket ON delivery_decisions(ticket_id, bundle_id);
CREATE TABLE IF NOT EXISTS delivery_policies (
  policy_id TEXT PRIMARY KEY,
  space_id TEXT NOT NULL,
  body_json TEXT NOT NULL,
  revoked_at INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_delivery_policies_space ON delivery_policies(space_id);`},
		{Version: 5, Name: "superbot_goal_intake", SQL: `CREATE TABLE IF NOT EXISTS superbot_goals (
  goal_id TEXT PRIMARY KEY,
  space_id TEXT NOT NULL,
  state TEXT NOT NULL,
  body_json TEXT NOT NULL,
  draft_digest TEXT NOT NULL DEFAULT '',
  version INTEGER NOT NULL,
  message_seq INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_superbot_goals_space ON superbot_goals(space_id, created_at, goal_id);
CREATE TABLE IF NOT EXISTS superbot_messages (
  event_id TEXT PRIMARY KEY,
  goal_id TEXT NOT NULL,
  ticket_id TEXT NOT NULL DEFAULT '',
  reminder_kind TEXT NOT NULL,
  reason_code TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL,
  emission_key TEXT NOT NULL,
  body_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  UNIQUE(goal_id, emission_key)
);
CREATE INDEX IF NOT EXISTS idx_superbot_messages_goal ON superbot_messages(goal_id, seq);
CREATE TABLE IF NOT EXISTS superbot_actions (
  action_id TEXT PRIMARY KEY,
  goal_id TEXT NOT NULL,
  ticket_id TEXT NOT NULL DEFAULT '',
  attempt_id TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL,
  generation INTEGER NOT NULL DEFAULT 0,
  replace_seq INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL,
  command_id TEXT NOT NULL,
  command_type TEXT NOT NULL,
  node_id TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  envelope_blob BLOB NOT NULL,
  body_json TEXT NOT NULL,
  result_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_superbot_actions_goal ON superbot_actions(goal_id, kind, replace_seq);
CREATE TABLE IF NOT EXISTS superbot_replacements (
  goal_id TEXT NOT NULL,
  replace_seq INTEGER NOT NULL,
  command_id TEXT NOT NULL,
  status TEXT NOT NULL,
  phase TEXT NOT NULL,
  from_attempt_id TEXT NOT NULL DEFAULT '',
  from_node_id TEXT NOT NULL DEFAULT '',
  from_session_id TEXT NOT NULL DEFAULT '',
  new_attempt_id TEXT NOT NULL DEFAULT '',
  new_node_id TEXT NOT NULL DEFAULT '',
  new_agent TEXT NOT NULL DEFAULT '',
  new_model_label TEXT NOT NULL DEFAULT '',
  new_session_id TEXT NOT NULL DEFAULT '',
  workspace_resolution_ref TEXT NOT NULL DEFAULT '',
  new_lease_refs_json TEXT NOT NULL DEFAULT '[]',
  new_checkpoint_refs_json TEXT NOT NULL DEFAULT '[]',
  approval_id TEXT NOT NULL DEFAULT '',
  failure_code TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(goal_id, replace_seq)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_superbot_replacements_one_in_progress ON superbot_replacements(goal_id) WHERE status = 'in_progress';`},
	}
}

func encodeScope(scope domain.NodeScope) (all int, ids string) {
	n := domain.NormalizeScope(scope)
	if n.All {
		return 1, "[]"
	}
	list := n.NodeIDs
	if list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return 0, string(b)
}

func decodeScope(all int, ids string) domain.NodeScope {
	if all != 0 {
		return domain.NodeScope{All: true}
	}
	var list []string
	if ids != "" {
		_ = json.Unmarshal([]byte(ids), &list)
	}
	return domain.NormalizeScope(domain.NodeScope{NodeIDs: list})
}

func scopeEqual(a, b domain.NodeScope) bool {
	na, nb := domain.NormalizeScope(a), domain.NormalizeScope(b)
	if na.All != nb.All || len(na.NodeIDs) != len(nb.NodeIDs) {
		return false
	}
	for i := range na.NodeIDs {
		if na.NodeIDs[i] != nb.NodeIDs[i] {
			return false
		}
	}
	return true
}

type queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type spaceRow struct {
	SpaceID              string
	Name                 string
	AuthorityKeyID       string
	AuthorityPublic      []byte
	AuthorityFingerprint string
	AuthVersion          uint64
	DirectorySeq         uint64
	CreatedAt            int64
	UpdatedAt            int64
}

type deviceRow struct {
	DeviceID         string
	Ed25519Public    []byte
	X25519Public     []byte
	Role             string
	NodeScope        domain.NodeScope
	Status           string
	RevokedAtVersion uint64
	CreatedAt        int64
	UpdatedAt        int64
}

type inviteRow struct {
	InviteID         string
	TokenDigest      []byte
	Role             string
	NodeScope        domain.NodeScope
	Status           string
	IssuedByDeviceID string
	IssuedAt         int64
	ExpiresAt        int64
	CreatedAt        int64
	UpdatedAt        int64
	RevokedAtVersion uint64
}

type claimRow struct {
	ClaimID           string
	InviteID          string
	DeviceID          string
	Ed25519Public     []byte
	X25519Public      []byte
	Nonce             string
	Status            string
	CreatedAt         int64
	ExpiresAt         int64
	DecidedAt         int64
	DecidedByDeviceID string
}

type nodeRow struct {
	NodeID                 string
	Ed25519Public          []byte
	X25519Public           []byte
	Name                   string
	Status                 string
	RevokedAtVersion       uint64
	RegisteredByDeviceID   string
	RegistrationDigest     []byte
	RegisteredAuthVersion  uint64
	RegisteredDirectorySeq uint64
	Endpoints              []domain.EndpointHint
	CreatedAt              int64
	UpdatedAt              int64
}

type snapshotRow struct {
	DirectorySeq uint64
	SpaceID      string
	AuthVersion  uint64
	IssuedAt     int64
	ValidUntil   int64
	Blob         []byte
	Signature    []byte
	Digest       []byte
}

type idemRow struct {
	Scope         string
	IdemKey       string
	RequestDigest []byte
	ResultDigest  []byte
	ResultJSON    string
	CreatedAt     int64
}

func loadSpace(ctx context.Context, q queryer) (*spaceRow, error) {
	row := q.QueryRowContext(ctx, `SELECT space_id, name, authority_key_id, authority_public, authority_fingerprint,
		auth_version, directory_seq, created_at, updated_at FROM spaces WHERE id = 1`)
	var s spaceRow
	var av, ds int64
	err := row.Scan(&s.SpaceID, &s.Name, &s.AuthorityKeyID, &s.AuthorityPublic, &s.AuthorityFingerprint,
		&av, &ds, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.AuthVersion = uint64(av)
	s.DirectorySeq = uint64(ds)
	return &s, nil
}

func scanDevice(sc interface{ Scan(...any) error }) (*deviceRow, error) {
	var d deviceRow
	var all int
	var ids string
	var rav int64
	err := sc.Scan(&d.DeviceID, &d.Ed25519Public, &d.X25519Public, &d.Role, &all, &ids,
		&d.Status, &rav, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	d.NodeScope = decodeScope(all, ids)
	d.RevokedAtVersion = uint64(rav)
	return &d, nil
}

func loadDeviceByID(ctx context.Context, q queryer, deviceID string) (*deviceRow, error) {
	row := q.QueryRowContext(ctx, `SELECT device_id, ed25519_public, x25519_public, role, scope_all, scope_node_ids,
		status, revoked_at_version, created_at, updated_at FROM devices WHERE device_id = ?`, deviceID)
	d, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return d, err
}

func findDevicesByAny(ctx context.Context, q queryer, deviceID string, edPub, xPub []byte) ([]*deviceRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT device_id, ed25519_public, x25519_public, role, scope_all, scope_node_ids,
		status, revoked_at_version, created_at, updated_at FROM devices
		WHERE device_id = ? OR ed25519_public = ? OR x25519_public = ? ORDER BY device_id`, deviceID, edPub, xPub)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*deviceRow
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func listDevices(ctx context.Context, q queryer) ([]*deviceRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT device_id, ed25519_public, x25519_public, role, scope_all, scope_node_ids,
		status, revoked_at_version, created_at, updated_at FROM devices ORDER BY device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*deviceRow
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func countActiveOwners(ctx context.Context, q queryer) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices WHERE role = ? AND status = ?`,
		string(domain.RoleOwner), domain.StatusActive).Scan(&n)
	return n, err
}

func scanInvite(sc interface{ Scan(...any) error }) (*inviteRow, error) {
	var inv inviteRow
	var all int
	var ids string
	var rav int64
	err := sc.Scan(&inv.InviteID, &inv.TokenDigest, &inv.Role, &all, &ids, &inv.Status,
		&inv.IssuedByDeviceID, &inv.IssuedAt, &inv.ExpiresAt, &inv.CreatedAt, &inv.UpdatedAt, &rav)
	if err != nil {
		return nil, err
	}
	inv.NodeScope = decodeScope(all, ids)
	inv.RevokedAtVersion = uint64(rav)
	return &inv, nil
}

const inviteColumns = `invite_id, token_digest, role, scope_all, scope_node_ids, status,
	issued_by_device_id, issued_at, expires_at, created_at, updated_at, revoked_at_version`

func loadInviteByID(ctx context.Context, q queryer, inviteID string) (*inviteRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE invite_id = ?`, inviteID)
	inv, err := scanInvite(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return inv, err
}

func loadInviteByDigest(ctx context.Context, q queryer, digest []byte) (*inviteRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+inviteColumns+` FROM invites WHERE token_digest = ?`, digest)
	inv, err := scanInvite(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return inv, err
}

func scanClaim(sc interface{ Scan(...any) error }) (*claimRow, error) {
	var c claimRow
	err := sc.Scan(&c.ClaimID, &c.InviteID, &c.DeviceID, &c.Ed25519Public, &c.X25519Public,
		&c.Nonce, &c.Status, &c.CreatedAt, &c.ExpiresAt, &c.DecidedAt, &c.DecidedByDeviceID)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

const claimColumns = `claim_id, invite_id, device_id, ed25519_public, x25519_public, nonce,
	status, created_at, expires_at, decided_at, decided_by_device_id`

func loadClaimByID(ctx context.Context, q queryer, claimID string) (*claimRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+claimColumns+` FROM invite_claims WHERE claim_id = ?`, claimID)
	c, err := scanClaim(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func loadClaimByInvite(ctx context.Context, q queryer, inviteID string) (*claimRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+claimColumns+` FROM invite_claims WHERE invite_id = ?`, inviteID)
	c, err := scanClaim(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func encodeEndpointsJSON(endpoints []domain.EndpointHint) (string, error) {
	if endpoints == nil {
		endpoints = []domain.EndpointHint{}
	}
	b, err := json.Marshal(endpoints)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeEndpointsJSON(raw string) ([]domain.EndpointHint, error) {
	if raw == "" {
		return nil, nil
	}
	var out []domain.EndpointHint
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func scanNode(sc interface{ Scan(...any) error }) (*nodeRow, error) {
	var n nodeRow
	var rav, ravAuth, ravSeq int64
	var endpointsJSON string
	err := sc.Scan(&n.NodeID, &n.Ed25519Public, &n.X25519Public, &n.Name, &n.Status, &rav,
		&n.RegisteredByDeviceID, &n.RegistrationDigest, &ravAuth, &ravSeq, &endpointsJSON, &n.CreatedAt, &n.UpdatedAt)
	if err != nil {
		return nil, err
	}
	n.RevokedAtVersion = uint64(rav)
	n.RegisteredAuthVersion = uint64(ravAuth)
	n.RegisteredDirectorySeq = uint64(ravSeq)
	n.Endpoints, err = decodeEndpointsJSON(endpointsJSON)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

const nodeColumns = `node_id, ed25519_public, x25519_public, name, status, revoked_at_version,
	registered_by_device_id, registration_digest, registered_auth_version, registered_directory_seq,
	endpoints_json, created_at, updated_at`

func loadNodeByID(ctx context.Context, q queryer, nodeID string) (*nodeRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE node_id = ?`, nodeID)
	n, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return n, err
}

func findNodesByKeys(ctx context.Context, q queryer, edPub, xPub []byte) ([]*nodeRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes
		WHERE ed25519_public = ? OR x25519_public = ? ORDER BY node_id`, edPub, xPub)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*nodeRow
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func listNodes(ctx context.Context, q queryer) ([]*nodeRow, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes ORDER BY node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*nodeRow
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func scanSnapshot(sc interface{ Scan(...any) error }) (*snapshotRow, error) {
	var s snapshotRow
	var seq, av int64
	err := sc.Scan(&seq, &s.SpaceID, &av, &s.IssuedAt, &s.ValidUntil, &s.Blob, &s.Signature, &s.Digest)
	if err != nil {
		return nil, err
	}
	s.DirectorySeq = uint64(seq)
	s.AuthVersion = uint64(av)
	return &s, nil
}

const snapshotColumns = `directory_seq, space_id, auth_version, issued_at, valid_until, blob, signature, digest`

func loadSnapshotBySeq(ctx context.Context, q queryer, seq uint64) (*snapshotRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+snapshotColumns+` FROM directory_snapshots WHERE directory_seq = ?`, int64(seq))
	s, err := scanSnapshot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

func loadLatestSnapshot(ctx context.Context, q queryer) (*snapshotRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+snapshotColumns+` FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`)
	s, err := scanSnapshot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return s, err
}

func loadIdem(ctx context.Context, q queryer, scope, key string) (*idemRow, error) {
	row := q.QueryRowContext(ctx, `SELECT scope, idem_key, request_digest, result_digest, result_json, created_at
		FROM idempotency_ops WHERE scope = ? AND idem_key = ?`, scope, key)
	var r idemRow
	err := row.Scan(&r.Scope, &r.IdemKey, &r.RequestDigest, &r.ResultDigest, &r.ResultJSON, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func insertIdem(ctx context.Context, q queryer, scope, key string, reqDigest, resDigest []byte, resJSON string, now int64) error {
	_, err := q.ExecContext(ctx, `INSERT INTO idempotency_ops(scope, idem_key, request_digest, result_digest, result_json, created_at)
		VALUES(?,?,?,?,?,?)`, scope, key, reqDigest, resDigest, resJSON, now)
	return err
}

type ticketRow struct {
	TicketID          string
	BootstrapID       string
	SpaceID           string
	BodyDigest        []byte
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	State             string
	IssuedAt          int64
	ExpiresAt         int64
	UsedAt            int64
	HandedOffAt       int64
	RevokedAt         int64
	CreatedAt         int64
	UpdatedAt         int64
}

const ticketColumns = `ticket_id, bootstrap_id, space_id, body_digest, device_tag, operator_tag,
	target_region, permission_ceiling, state, issued_at, expires_at, used_at, handed_off_at,
	revoked_at, created_at, updated_at`

func scanTicket(sc interface{ Scan(...any) error }) (*ticketRow, error) {
	var t ticketRow
	if err := sc.Scan(&t.TicketID, &t.BootstrapID, &t.SpaceID, &t.BodyDigest, &t.DeviceTag,
		&t.OperatorTag, &t.TargetRegion, &t.PermissionCeiling, &t.State, &t.IssuedAt, &t.ExpiresAt,
		&t.UsedAt, &t.HandedOffAt, &t.RevokedAt, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, err
	}
	return &t, nil
}

func loadTicketByID(ctx context.Context, q queryer, ticketID string) (*ticketRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+ticketColumns+` FROM enrollment_tickets WHERE ticket_id = ?`, ticketID)
	t, err := scanTicket(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

func loadTicketByBootstrap(ctx context.Context, q queryer, bootstrapID string) (*ticketRow, error) {
	row := q.QueryRowContext(ctx, `SELECT `+ticketColumns+` FROM enrollment_tickets WHERE bootstrap_id = ?`, bootstrapID)
	t, err := scanTicket(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

type ticketBootstrapNode struct {
	BootstrapID        string
	SpaceID            string
	TicketID           string
	NodeID             string
	NodeKeyFingerprint string
	CreatedAt          int64
}

func loadBootstrapNode(ctx context.Context, q queryer, bootstrapID string) (*ticketBootstrapNode, error) {
	row := q.QueryRowContext(ctx, `SELECT bootstrap_id, space_id, ticket_id, node_id, node_key_fingerprint, created_at
		FROM enrollment_bootstrap_nodes WHERE bootstrap_id = ?`, bootstrapID)
	var b ticketBootstrapNode
	err := row.Scan(&b.BootstrapID, &b.SpaceID, &b.TicketID, &b.NodeID, &b.NodeKeyFingerprint, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}
