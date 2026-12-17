package lemonadev1

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestWorkspaceReadRPCFieldNumbers(t *testing.T) {
	cases := []struct {
		name   string
		msg    proto.Message
		fields map[string]protoreflect.FieldNumber
	}{
		{"worktree", &WorktreeView{}, map[string]protoreflect.FieldNumber{
			"worktree_id": 1, "repository_id": 2, "attempt_id": 3, "base_sha": 4,
			"head_sha": 5, "tree_sha": 6, "branch": 7, "status": 8, "clean": 9,
		}},
		{"workspace", &WorkspaceView{}, map[string]protoreflect.FieldNumber{
			"spec_id": 1, "attempt_id": 2, "worktrees": 3, "prefixes": 4,
		}},
		{"lease", &WorktreeLeaseView{}, map[string]protoreflect.FieldNumber{
			"lease_id": 1, "worktree_id": 2, "repository_id": 3, "attempt_id": 4,
			"session_id": 5, "epoch": 6, "state": 7, "expires_at": 8, "checkpoint_seq": 9,
		}},
		{"checkpoint", &WorkspaceCheckpointView{}, map[string]protoreflect.FieldNumber{
			"checkpoint_id": 1, "worktree_id": 2, "lease_id": 3, "head_sha": 4,
			"tree_sha": 5, "untracked_files": 6, "event_cursor": 7, "seq": 8, "created_at": 9,
		}},
	}
	for _, tc := range cases {
		fields := tc.msg.ProtoReflect().Descriptor().Fields()
		if fields.Len() != len(tc.fields) {
			t.Fatalf("%s field count = %d, want %d", tc.name, fields.Len(), len(tc.fields))
		}
		for name, want := range tc.fields {
			f := fields.ByName(protoreflect.Name(name))
			if f == nil || f.Number() != want {
				t.Fatalf("%s.%s number = %v, want %d", tc.name, name, f, want)
			}
		}
		if fields.ByName("path") != nil || fields.ByName("stderr") != nil || fields.ByName("cwd") != nil {
			t.Fatalf("%s exposes path or stderr", tc.name)
		}
	}
}

func TestWorkspaceReadRequestFieldNumbers(t *testing.T) {
	cases := []struct {
		msg  proto.Message
		want map[string]protoreflect.FieldNumber
	}{
		{&GetWorkspaceRequest{}, map[string]protoreflect.FieldNumber{"read_request": 1, "spec_id": 2}},
		{&GetWorktreeRequest{}, map[string]protoreflect.FieldNumber{"read_request": 1, "worktree_id": 2}},
		{&GetLeaseRequest{}, map[string]protoreflect.FieldNumber{"read_request": 1, "lease_id": 2}},
		{&ListCheckpointsRequest{}, map[string]protoreflect.FieldNumber{"read_request": 1, "worktree_id": 2}},
	}
	for _, tc := range cases {
		fields := tc.msg.ProtoReflect().Descriptor().Fields()
		for name, want := range tc.want {
			f := fields.ByName(protoreflect.Name(name))
			if f == nil || f.Number() != want {
				t.Fatalf("%T.%s number = %v, want %d", tc.msg, name, f, want)
			}
		}
	}
}
