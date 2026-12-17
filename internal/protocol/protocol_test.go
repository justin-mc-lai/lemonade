package protocol_test

import (
	"testing"

	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
)

func TestGeneratedContract(t *testing.T) {
	if got := lemonadev1.File_lemonade_v1_control_proto.Services().ByName("ControlService").FullName(); string(got) != "lemonade.v1.ControlService" {
		t.Fatalf("unexpected control service: %s", got)
	}
	if got := lemonadev1.File_lemonade_v1_node_proto.Services().ByName("NodeService").FullName(); string(got) != "lemonade.v1.NodeService" {
		t.Fatalf("unexpected node service: %s", got)
	}
	if lemonadev1connect.ControlServiceName != "lemonade.v1.ControlService" || lemonadev1connect.NodeServiceName != "lemonade.v1.NodeService" {
		t.Fatal("connect service names mismatch")
	}
	req := &lemonadev1.InitializeSpaceRequest{SpaceName: "home", Device: &lemonadev1.DevicePublicKeys{DeviceId: "dev_1"}, Nonce: "n", IdempotencyKey: "k"}
	if req.GetSpaceName() != "home" || req.GetDevice().GetDeviceId() != "dev_1" {
		t.Fatal("proto message roundtrip failed")
	}
	snap := &lemonadev1.SignedDirectorySnapshot{DirectorySeq: 2, AuthVersion: 1}
	if snap.GetDirectorySeq() != 2 || snap.GetAuthVersion() != 1 {
		t.Fatal("snapshot proto fields mismatch")
	}
}
