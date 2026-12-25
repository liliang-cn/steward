package knowledge

import (
	"context"
	"testing"

	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

func TestApprovedMergesAreMadeAgain(t *testing.T) {
	ctx, s := context.Background(), keywordStore(t)
	if _, err := s.writeDocumentGraph(ctx, "doc", &DocumentGraph{Entities: []cortexdb.ToolEntityInput{
		{Name: "storage pool", Type: "Pool"}, {Name: "StoragePool", Type: "Pool"},
		{Name: "volume group", Type: "Group"}, {Name: "VolumeGroup", Type: "Group"},
		{Name: "WRITECACHE", Type: "Layer"}, {Name: "write cache", Type: "Device"},
	}}); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		n, err := s.db.Graph().GetNode(ctx, cortexdb.EntityNodeID(name))
		return err == nil && n != nil
	}
	groups := []SpellingGroup{
		{Canonical: "storage pool", Aliases: []string{"StoragePool", "not in this base"}},
		{Canonical: "gone", Aliases: []string{"volume group", "VolumeGroup"}},
		{Canonical: "WRITECACHE", Aliases: []string{"write cache"}},
		{Canonical: "gone", Aliases: []string{"also gone"}},
	}
	for _, dry := range []bool{true, false} {
		rep, skipped, err := s.ApplyMerges(ctx, groups, dry)
		if err != nil || rep.Merged != 2 || len(skipped) != 1 {
			t.Fatalf("dry=%v: %+v, skipped %v, %v", dry, rep, skipped, err)
		}
		if exists("StoragePool") != dry || exists("VolumeGroup") != dry {
			t.Errorf("dry=%v: wrong nodes left", dry)
		}
	}
	if !exists("storage pool") || !exists("volume group") || !exists("write cache") || !exists("WRITECACHE") {
		t.Error("an entity that should stand is gone")
	}
	if rep, _, err := s.ApplyMerges(ctx, groups, false); err != nil || rep.Merged != 0 {
		t.Errorf("a second time: %+v, %v", rep, err)
	}
}
