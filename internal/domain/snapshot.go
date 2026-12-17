package domain

import (
	"crypto/ed25519"
	"sort"
)

const (
	DomainSpaceInit         = "lemonade.space-init.v1"
	DomainInviteClaim       = "lemonade.invite-claim.v1"
	DomainSpaceOp           = "lemonade.space-op.v1"
	DomainNodeRegister      = "lemonade.node-register.v1"
	DomainCommand           = "lemonade.command.v1"
	DomainReadRequest       = "lemonade.read-request.v1"
	DomainApprovalInput     = "lemonade.approval-input.v1"
	DomainDirectorySnapshot = "lemonade.directory-snapshot.v1"
	DomainTransportAuth     = "lemonade.transport-auth.v1"
	DomainNodeEndpoints     = "lemonade.node-endpoints.v1"
)

type DeviceEntry struct {
	DeviceID         string
	Ed25519Public    []byte
	X25519Public     []byte
	Role             string
	Status           string
	NodeScope        NodeScope
	RevokedAtVersion uint64
}

type NodeEntry struct {
	NodeID           string
	Ed25519Public    []byte
	X25519Public     []byte
	Name             string
	Status           string
	RevokedAtVersion uint64
	Endpoints        []EndpointHint
}

type DirectorySnapshot struct {
	SpaceID        string
	DirectorySeq   uint64
	AuthVersion    uint64
	IssuedAt       int64
	ValidUntil     int64
	AuthorityKeyID string
	Devices        []DeviceEntry
	Nodes          []NodeEntry
}

type SignedSnapshot struct {
	Blob         []byte
	Signature    []byte
	Digest       []byte
	DirectorySeq uint64
	AuthVersion  uint64
	IssuedAt     int64
	ValidUntil   int64
	SpaceID      string
}

type DirectoryVersion struct {
	SpaceID      string
	DirectorySeq uint64
	AuthVersion  uint64
	Digest       []byte
	IssuedAt     int64
	ValidUntil   int64
}

func deviceEntryValue(d DeviceEntry) Value {
	ids := make([]Value, 0, len(d.NodeScope.NodeIDs))
	for _, id := range d.NodeScope.NodeIDs {
		ids = append(ids, TextValue(id))
	}
	return StructValue(
		F(1, TextValue(d.DeviceID)),
		F(2, BytesValue(d.Ed25519Public)),
		F(3, BytesValue(d.X25519Public)),
		F(4, TextValue(d.Role)),
		F(5, TextValue(d.Status)),
		F(6, BoolValue(d.NodeScope.All)),
		F(7, ListValue(ids...)),
		F(8, U64Value(d.RevokedAtVersion)),
	)
}

func nodeEntryValue(n NodeEntry) Value {
	endpoints := SortEndpointHints(n.Endpoints)
	eps := make([]Value, 0, len(endpoints))
	for _, ep := range endpoints {
		eps = append(eps, StructValue(
			F(1, TextValue(ep.Kind)),
			F(2, TextValue(ep.Address)),
		))
	}
	return StructValue(
		F(1, TextValue(n.NodeID)),
		F(2, BytesValue(n.Ed25519Public)),
		F(3, BytesValue(n.X25519Public)),
		F(4, TextValue(n.Name)),
		F(5, TextValue(n.Status)),
		F(6, U64Value(n.RevokedAtVersion)),
		F(7, ListValue(eps...)),
	)
}

func snapshotValue(s *DirectorySnapshot) Value {
	devices := make([]DeviceEntry, len(s.Devices))
	copy(devices, s.Devices)
	sort.Slice(devices, func(i, j int) bool { return devices[i].DeviceID < devices[j].DeviceID })
	devVals := make([]Value, 0, len(devices))
	for _, d := range devices {
		d.NodeScope = NormalizeScope(d.NodeScope)
		devVals = append(devVals, deviceEntryValue(d))
	}
	nodes := make([]NodeEntry, len(s.Nodes))
	copy(nodes, s.Nodes)
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].NodeID < nodes[j].NodeID })
	nodeVals := make([]Value, 0, len(nodes))
	for _, n := range nodes {
		nodeVals = append(nodeVals, nodeEntryValue(n))
	}
	return StructValue(
		F(1, TextValue(s.SpaceID)),
		F(2, U64Value(s.DirectorySeq)),
		F(3, U64Value(s.AuthVersion)),
		F(4, U64Value(uint64(s.IssuedAt))),
		F(5, U64Value(uint64(s.ValidUntil))),
		F(6, TextValue(s.AuthorityKeyID)),
		F(7, ListValue(devVals...)),
		F(8, ListValue(nodeVals...)),
	)
}

func decodeSnapshotValue(v Value) (*DirectorySnapshot, error) {
	if v.Kind != KindStruct {
		return nil, Err(CodeInvalidPayload)
	}
	s := &DirectorySnapshot{}
	var err error
	if s.SpaceID, err = FieldText(v, 1); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	if s.DirectorySeq, err = fieldU64(v, 2); err != nil {
		return nil, err
	}
	if s.AuthVersion, err = fieldU64(v, 3); err != nil {
		return nil, err
	}
	var ts uint64
	if ts, err = fieldU64(v, 4); err != nil {
		return nil, err
	}
	s.IssuedAt = int64(ts)
	if ts, err = fieldU64(v, 5); err != nil {
		return nil, err
	}
	s.ValidUntil = int64(ts)
	if s.AuthorityKeyID, err = FieldText(v, 6); err != nil {
		return nil, Err(CodeInvalidPayload)
	}
	devVal, ok := StructField(v, 7)
	if !ok || devVal.Kind != KindList {
		return nil, Err(CodeInvalidPayload)
	}
	for _, item := range devVal.List {
		d, err := decodeDeviceEntry(item)
		if err != nil {
			return nil, err
		}
		s.Devices = append(s.Devices, d)
	}
	nodeVal, ok := StructField(v, 8)
	if !ok || nodeVal.Kind != KindList {
		return nil, Err(CodeInvalidPayload)
	}
	for _, item := range nodeVal.List {
		n, err := decodeNodeEntry(item)
		if err != nil {
			return nil, err
		}
		s.Nodes = append(s.Nodes, n)
	}
	return s, nil
}

func decodeDeviceEntry(v Value) (DeviceEntry, error) {
	var d DeviceEntry
	var err error
	if d.DeviceID, err = FieldText(v, 1); err != nil {
		return d, Err(CodeInvalidPayload)
	}
	if d.Ed25519Public, err = fieldBytes(v, 2); err != nil {
		return d, err
	}
	if d.X25519Public, err = fieldBytes(v, 3); err != nil {
		return d, err
	}
	if d.Role, err = FieldText(v, 4); err != nil {
		return d, Err(CodeInvalidPayload)
	}
	if d.Status, err = FieldText(v, 5); err != nil {
		return d, Err(CodeInvalidPayload)
	}
	all, err := fieldBool(v, 6)
	if err != nil {
		return d, err
	}
	idsVal, ok := StructField(v, 7)
	if !ok || idsVal.Kind != KindList {
		return d, Err(CodeInvalidPayload)
	}
	var ids []string
	for _, it := range idsVal.List {
		if it.Kind != KindText {
			return d, Err(CodeInvalidPayload)
		}
		ids = append(ids, it.Text)
	}
	d.NodeScope = NormalizeScope(NodeScope{All: all, NodeIDs: ids})
	if d.RevokedAtVersion, err = fieldU64(v, 8); err != nil {
		return d, err
	}
	return d, nil
}

func decodeNodeEntry(v Value) (NodeEntry, error) {
	var n NodeEntry
	var err error
	if n.NodeID, err = FieldText(v, 1); err != nil {
		return n, Err(CodeInvalidPayload)
	}
	if n.Ed25519Public, err = fieldBytes(v, 2); err != nil {
		return n, err
	}
	if n.X25519Public, err = fieldBytes(v, 3); err != nil {
		return n, err
	}
	if n.Name, err = FieldText(v, 4); err != nil {
		return n, Err(CodeInvalidPayload)
	}
	if n.Status, err = FieldText(v, 5); err != nil {
		return n, Err(CodeInvalidPayload)
	}
	if n.RevokedAtVersion, err = fieldU64(v, 6); err != nil {
		return n, err
	}
	if epVal, ok := StructField(v, 7); ok {
		if epVal.Kind != KindList {
			return n, Err(CodeInvalidPayload)
		}
		for _, item := range epVal.List {
			if item.Kind != KindStruct {
				return n, Err(CodeInvalidPayload)
			}
			kind, err := FieldText(item, 1)
			if err != nil {
				return n, Err(CodeInvalidPayload)
			}
			addr, err := FieldText(item, 2)
			if err != nil {
				return n, Err(CodeInvalidPayload)
			}
			h := EndpointHint{Kind: kind, Address: addr}
			if err := ValidateEndpointHint(h); err != nil {
				return n, Err(CodeInvalidPayload)
			}
			n.Endpoints = append(n.Endpoints, h)
		}
		if err := ValidateEndpointHints(n.Endpoints); err != nil {
			return n, Err(CodeInvalidPayload)
		}
	}
	return n, nil
}

func SignDirectorySnapshot(priv ed25519.PrivateKey, snap *DirectorySnapshot) (blob, sig, digest []byte, err error) {
	blob, err = SignedBytes(DomainDirectorySnapshot, snapshotValue(snap))
	if err != nil {
		return nil, nil, nil, err
	}
	sig = ed25519.Sign(priv, blob)
	digest = SHA256(blob)
	return blob, sig, digest, nil
}

func VerifyDirectorySnapshot(pub ed25519.PublicKey, blob, sig []byte) (*DirectorySnapshot, error) {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return nil, Err(CodeInvalidSignature)
	}
	if !ed25519.Verify(pub, blob, sig) {
		return nil, Err(CodeInvalidSignature)
	}
	dom, v, err := DecodeSigned(blob)
	if err != nil || dom != DomainDirectorySnapshot {
		return nil, Err(CodeInvalidSignature)
	}
	snap, err := decodeSnapshotValue(v)
	if err != nil {
		return nil, Err(CodeInvalidSignature)
	}
	return snap, nil
}

func fieldU64(v Value, tag uint16) (uint64, error) {
	f, ok := StructField(v, tag)
	if !ok || f.Kind != KindU64 {
		return 0, Err(CodeInvalidPayload)
	}
	return f.U64, nil
}

func fieldBytes(v Value, tag uint16) ([]byte, error) {
	f, ok := StructField(v, tag)
	if !ok || f.Kind != KindBytes {
		return nil, Err(CodeInvalidPayload)
	}
	return f.Bytes, nil
}

func fieldBool(v Value, tag uint16) (bool, error) {
	f, ok := StructField(v, tag)
	if !ok || f.Kind != KindBool {
		return false, Err(CodeInvalidPayload)
	}
	return f.Bool, nil
}

func fieldText(v Value, tag uint16) (string, error) {
	f, ok := StructField(v, tag)
	if !ok || f.Kind != KindText {
		return "", Err(CodeInvalidPayload)
	}
	return f.Text, nil
}
